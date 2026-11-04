package notifier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/domain"
	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/engine"
	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/store/sqlite"
)

type sent struct{ chat, text, uuid string }

type fakeSender struct {
	msgs []sent
	mu   sync.Mutex
	fail int
}

func (f *fakeSender) SendText(_ context.Context, chat, text, uuid string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail > 0 {
		f.fail--
		return "", errors.New("lark down")
	}
	f.msgs = append(f.msgs, sent{chat, text, uuid})
	return "om_x", nil
}

func (f *fakeSender) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.msgs))
	for _, m := range f.msgs {
		out = append(out, m.text)
	}
	return out
}

const (
	openCollector = "ou_4df246d7bdd235a7337bfb453b38da5d"
	openEditor    = "ou_e8b7e1e4076dbfbaf88c55078794b5eb"
	openVan       = "ou_1fca25427af132224142dd3abdda906d"
)

type rig struct {
	st     *sqlite.Store
	eng    *engine.Engine
	sender *fakeSender
	n      *Notifier
	now    time.Time
	runID  int64
}

func newRig(t *testing.T, opt Options) *rig {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlite.Migrate(db); err != nil {
		t.Fatal(err)
	}
	r := &rig{st: sqlite.New(db), sender: &fakeSender{}, now: time.Now()}
	r.eng = engine.New(r.st)
	opt.Now = func() time.Time { return r.now }
	r.n = New(r.st, r.eng, r.sender, opt, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return r
}

func (r *rig) agent(t *testing.T, role string) (domain.Agent, domain.Role) {
	t.Helper()
	ctx := context.Background()
	a, err := r.st.Q().ActiveAgentByRole(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	ro, _ := r.st.Q().GetRole(ctx, role)
	return a, ro
}

func (r *rig) trigger(t *testing.T) {
	t.Helper()
	editor, role := r.agent(t, "editor")
	res, err := r.eng.Trigger(context.Background(), editor, role, "daily_news", "2026-09-16", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.runID = res.Run.ID
}

func (r *rig) task(t *testing.T, code string) domain.Task {
	t.Helper()
	ts, _ := r.st.Q().ListTasksByRun(context.Background(), r.runID)
	for _, tk := range ts {
		if tk.StageCode == code {
			return tk
		}
	}
	t.Fatalf("no task %s", code)
	return domain.Task{}
}

func (r *rig) flush(t *testing.T) int {
	t.Helper()
	n, err := r.n.Flush(context.Background())
	if err != nil {
		t.Fatalf("flush: %v", err)
	}
	return n
}

func TestFlushSendsDispatchWithAtTagOnce(t *testing.T) {
	r := newRig(t, Options{})
	r.trigger(t) // intake 自动派工 → dispatched 通知情报收集员
	if got := r.flush(t); got != 1 {
		t.Fatalf("want 1 sent, got %d", got)
	}
	m := r.sender.msgs[0]
	if m.chat != "oc_c7484358fbf366ba1c806e9d65db3103" || !strings.HasPrefix(m.uuid, "csw-outbox-") {
		t.Fatalf("chat/uuid: %+v", m)
	}
	if !strings.Contains(m.text, `<at user_id="`+openCollector+`">情报收集员</at>`) || !strings.Contains(m.text, "新派工") {
		t.Fatalf("text: %s", m.text)
	}
	if got := r.flush(t); got != 0 {
		t.Fatalf("same event must not be sent twice, got %d", got)
	}
}

func TestFlushRetriesWithBackoffThenDead(t *testing.T) {
	r := newRig(t, Options{MaxAttempts: 2})
	r.trigger(t)
	r.sender.fail = 5
	if got := r.flush(t); got != 0 {
		t.Fatalf("failed send counted: %d", got)
	}
	if got := r.flush(t); got != 0 { // 未到退避时间，不重领
		t.Fatalf("should wait for backoff, sent %d", got)
	}
	r.now = r.now.Add(10 * time.Second)
	r.flush(t) // 第二次失败 → 达上限转 dead
	var status string
	var attempts int
	if err := r.st.DB().QueryRow(`SELECT status, attempts FROM outbox ORDER BY id LIMIT 1`).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "dead" || attempts != 2 {
		t.Fatalf("want dead after 2 attempts, got %s/%d", status, attempts)
	}
}

func TestFlushRetrySucceeds(t *testing.T) {
	r := newRig(t, Options{})
	r.trigger(t)
	r.sender.fail = 1
	r.flush(t)
	r.now = r.now.Add(6 * time.Second)
	if got := r.flush(t); got != 1 {
		t.Fatalf("retry should send, got %d", got)
	}
}

func TestDryRunDoesNotSend(t *testing.T) {
	r := newRig(t, Options{DryRun: true})
	r.trigger(t)
	if got := r.flush(t); got != 1 || len(r.sender.msgs) != 0 {
		t.Fatalf("dry-run: counted=%d sent=%d", got, len(r.sender.msgs))
	}
}

func TestStaleBacklogNotSent(t *testing.T) {
	r := newRig(t, Options{})
	r.trigger(t)
	r.now = r.now.Add(2 * time.Hour)
	if got := r.flush(t); got != 0 || len(r.sender.msgs) != 0 {
		t.Fatalf("stale backlog must not be sent: %d", got)
	}
	var status string
	_ = r.st.DB().QueryRow(`SELECT status FROM outbox ORDER BY id LIMIT 1`).Scan(&status)
	if status != "dead" {
		t.Fatalf("stale row want dead, got %s", status)
	}
}

func TestVanTargetOnlyFromGate(t *testing.T) {
	r := newRig(t, Options{})
	rs := roster{"editor": {OpenID: openEditor, Name: "主编"}, "van": {OpenID: openVan, Name: "Van"}}
	bad := domain.Outbox{EventType: domain.EvtDispatched, TargetRole: "van", PayloadJSON: `{"hub_role":"editor","run_id":1,"stage_name":"x","task_id":2}`}
	text, down := render(bad, rs)
	if !down || strings.Contains(text, openVan) || !strings.Contains(text, openEditor) {
		t.Fatalf("non-gate van target must downgrade to hub: %s", text)
	}
	ok := domain.Outbox{EventType: domain.EvtGatePassed, TargetRole: "van", CCRoles: "editor",
		PayloadJSON: `{"hub_role":"editor","run_id":1,"stage_name":"07-完整审核稿","version":2,"next_reviewer":"van","next_gate_name":"Van全文","passed_gate_name":"主编定点编辑","download_url":"https://x/v2.zip"}`}
	text, down = render(ok, rs)
	if down || !strings.Contains(text, `<at user_id="`+openVan+`">Van</at>`) || !strings.Contains(text, "抄送 <at user_id=\""+openEditor) {
		t.Fatalf("gate van target: %s", text)
	}
	_ = r
}

func TestRosterMissFallsBackToHub(t *testing.T) {
	rs := roster{"editor": {OpenID: openEditor, Name: "主编"}}
	o := domain.Outbox{EventType: domain.EvtDispatched, TargetRole: "xhswriter", PayloadJSON: `{"hub_role":"editor","run_id":1,"stage_name":"10-小红书改编","task_id":9}`}
	text, _ := render(o, rs)
	if !strings.Contains(text, "花名册无此角色") || !strings.Contains(text, openEditor) {
		t.Fatalf("roster miss should cc hub: %s", text)
	}
}

func TestOverdueScanNotifiesOnce(t *testing.T) {
	r := newRig(t, Options{})
	r.trigger(t)
	r.flush(t)
	intake := r.task(t, "intake")
	if _, err := r.st.DB().Exec(`UPDATE tasks SET due_at='2000-01-01T00:00:00Z' WHERE id=?`, intake.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := r.n.ScanOverdue(context.Background()); err != nil || n != 1 {
		t.Fatalf("scan: n=%d err=%v", n, err)
	}
	if n, _ := r.n.ScanOverdue(context.Background()); n != 0 {
		t.Fatalf("overdue must be notified once, got %d", n)
	}
	if got := r.flush(t); got != 1 {
		t.Fatalf("overdue message: %d", got)
	}
	last := r.sender.texts()[len(r.sender.msgs)-1]
	if !strings.Contains(last, "已逾期") || !strings.Contains(last, openCollector) || !strings.Contains(last, "抄送 <at user_id=\""+openEditor) {
		t.Fatalf("overdue text: %s", last)
	}
}

func TestProgressCardAfterStagePassedOnce(t *testing.T) {
	r := newRig(t, Options{})
	r.trigger(t)
	r.flush(t)
	collector, _ := r.agent(t, "collector")
	if _, err := r.eng.Submit(context.Background(), collector, r.task(t, "intake").ID, engine.SubmitInput{DownloadURL: "http://x/intake"}); err != nil {
		t.Fatal(err)
	}
	// v4 起 01 有主编首批校准闸：先过闸，才会 stage_passed 并派 02。
	editor, editorRole := r.agent(t, "editor")
	intake := r.task(t, "intake")
	dl, err := r.st.Q().ListDeliverablesByTask(context.Background(), intake.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out domain.Deliverable
	for _, d := range dl {
		if d.Kind != domain.KindDispatch {
			out = d
		}
	}
	if _, err := r.eng.Review(context.Background(), editor, editorRole, out.ID,
		engine.ReviewInput{Verdict: domain.VerdictPass, Comment: "方向可以"}); err != nil {
		t.Fatal(err)
	}
	r.flush(t) // stage_passed + shortlist dispatched → 一张进度卡
	cards := 0
	for _, s := range r.sender.texts() {
		if strings.Contains(s, "进度】") {
			cards++
			if !strings.Contains(s, "已交付 1/11") {
				t.Fatalf("progress card: %s", s)
			}
		}
	}
	if cards != 1 {
		t.Fatalf("want exactly 1 progress card, got %d: %v", cards, r.sender.texts())
	}
	// 摘要未变不再发。
	n := len(r.sender.msgs)
	r.n.progressCard(context.Background(), domain.Chat{ChatKey: "oc"}, r.runID)
	if len(r.sender.msgs) != n {
		t.Fatalf("unchanged digest must not resend progress card")
	}
}

func TestStallScanRemindsThenEscalates(t *testing.T) {
	r := newRig(t, Options{})
	r.trigger(t)
	r.flush(t)
	intake := r.task(t, "intake")
	if _, err := r.st.DB().Exec(`UPDATE tasks SET dispatched_at=strftime('%Y-%m-%dT%H:%M:%SZ','now','-20 minutes') WHERE id=?`, intake.ID); err != nil {
		t.Fatal(err)
	}
	// 第一轮只提醒执行者（升级须在提醒之后）；第二轮升级主编；之后不再重复。
	for i, want := range []int{1, 1, 0} {
		if n, err := r.n.ScanStalls(context.Background()); err != nil || n != want {
			t.Fatalf("scan %d: n=%d want %d err=%v", i+1, n, want, err)
		}
	}
	if got := r.flush(t); got != 2 {
		t.Fatalf("stall messages: %d", got)
	}
	texts := r.sender.texts()
	remind, escalate := texts[len(texts)-2], texts[len(texts)-1]
	if !strings.Contains(remind, "仍未接单：请先接单") || !strings.Contains(remind, openCollector) {
		t.Fatalf("remind text: %s", remind)
	}
	if !strings.Contains(escalate, "请改派、重开或取消") || !strings.Contains(escalate, openEditor) {
		t.Fatalf("escalate text: %s", escalate)
	}
}

// TestReviewWaitScanPacesThenEscalates 待审提醒：15 分钟第一次，同一档不重发，隔够了再发；
// 提醒满三次白天升级 @Van 抄送主编，夜里不升级。09-28 r56 #592 在待审上停了八小时没人提醒。
func TestReviewWaitScanPacesThenEscalates(t *testing.T) {
	r := newRig(t, Options{})
	ctx := context.Background()
	r.trigger(t)
	collector, _ := r.agent(t, "collector")
	intake := r.task(t, "intake")
	d, err := r.eng.Submit(ctx, collector, intake.ID, engine.SubmitInput{DownloadURL: "http://x/intake"})
	if err != nil {
		t.Fatal(err)
	}
	r.flush(t)
	back := func(col string, minutes int) {
		t.Helper()
		table := "review_reminders"
		key := "deliverable_id"
		if col == "created_at" {
			table, key = "deliverables", "id"
		}
		if _, err := r.st.DB().Exec(`UPDATE `+table+` SET `+col+`=strftime('%Y-%m-%dT%H:%M:%SZ','now',?) WHERE `+key+`=?`,
			"-"+itoa(minutes)+" minutes", d.ID); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(want int) {
		t.Helper()
		if n, err := r.n.ScanReviewWaits(ctx); err != nil || n != want {
			t.Fatalf("scan: n=%d want %d err=%v", n, want, err)
		}
	}

	scan(0) // 刚交上去
	back("created_at", 16)
	scan(1)
	scan(0) // 同一档不重发
	back("last_reminded_at", 16)
	scan(1)
	back("last_reminded_at", 31)
	scan(1)
	if got := r.flush(t); got != 3 {
		t.Fatalf("三条待审提醒，发了 %d", got)
	}
	remind := r.sender.texts()[len(r.sender.texts())-1]
	if !strings.Contains(remind, "待审已") || !strings.Contains(remind, "第 3 次提醒") || !strings.Contains(remind, openEditor) {
		t.Fatalf("提醒文案：%s", remind)
	}

	// 提醒满三次：夜里（北京时间 02:00）不升级，白天（10:00）升级 @Van 抄送主编
	day := time.Now().In(domain.Beijing)
	r.now = time.Date(day.Year(), day.Month(), day.Day(), 2, 0, 0, 0, domain.Beijing)
	scan(0)
	r.now = time.Date(day.Year(), day.Month(), day.Day(), 10, 0, 0, 0, domain.Beijing).Add(24 * time.Hour)
	if n, err := r.n.ScanReviewWaits(ctx); err != nil || n < 1 {
		t.Fatalf("白天该升级：n=%d err=%v", n, err)
	}
	// 发送按真时钟：outbox 的落库时间是数据库的 now，拨过的时钟会被当成积压丢掉
	r.now = time.Now()
	r.flush(t)
	var esc string
	for _, s := range r.sender.texts() {
		if strings.Contains(s, "仍无动作，请过问") {
			esc = s
		}
	}
	if !strings.Contains(esc, openVan) || !strings.Contains(esc, "抄送") || !strings.Contains(esc, openEditor) {
		t.Fatalf("升级文案：%q", esc)
	}
	if n, _ := r.n.ScanReviewWaits(ctx); n != 0 {
		t.Fatalf("升级只一次、这一档也提醒过了：n=%d", n)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// TestIdleTextForHubOwnTask 中枢自己产出的任务（03 / 07）无活动提醒不给「心跳」这个出口；
// 执行者的照旧可以心跳。09-29 r56 #594：主编每次被叫醒补一次心跳就收尾，03 挪了一个下午。
func TestIdleTextForHubOwnTask(t *testing.T) {
	r := roster{"editor": {OpenID: openEditor, Name: "主编"}, "collector": {OpenID: openCollector, Name: "情报收集员"}}
	hub := domain.Outbox{EventType: domain.EvtTaskIdle, TargetRole: "editor",
		PayloadJSON: `{"run_id":56,"task_id":594,"stage_name":"03-选题方案","role_code":"editor","hub_role":"editor","minutes":10}`}
	text, _ := render(hub, r)
	if strings.Contains(text, "心跳或产物：请提交、心跳") || !strings.Contains(text, "连续做到提交") {
		t.Fatalf("中枢自产任务的提醒：%s", text)
	}
	worker := domain.Outbox{EventType: domain.EvtTaskIdle, TargetRole: "collector",
		PayloadJSON: `{"run_id":56,"task_id":592,"stage_name":"01-情报逐条","role_code":"collector","hub_role":"editor","minutes":10}`}
	if text, _ := render(worker, r); !strings.Contains(text, "请提交、心跳或报告失败") {
		t.Fatalf("执行者的提醒照旧：%s", text)
	}
}

// TestHubNoticeAtsAllRecipientsIncludingVan 中枢点名的群消息：Van 可主送，收件人全部真 @ 在开头，正文原样。
func TestHubNoticeAtsAllRecipientsIncludingVan(t *testing.T) {
	r := roster{"editor": {OpenID: openEditor, Name: "主编"}, "van": {OpenID: openVan, Name: "Van"},
		"collector": {OpenID: openCollector, Name: "情报收集员"}}
	o := domain.Outbox{EventType: domain.EvtHubNotice, TargetRole: "van", CCRoles: "collector",
		PayloadJSON: `{"run_id":80,"hub_role":"editor","text":"请确认风林火山是否接受两图例外"}`}
	text, down := render(o, r)
	if down {
		t.Fatal("中枢点名发给 Van 的不应降级给中枢")
	}
	want := `【r80·主编】<at user_id="` + openVan + `">Van</at> <at user_id="` + openCollector + `">情报收集员</at> 请确认风林火山是否接受两图例外`
	if text != want {
		t.Fatalf("got  %q\nwant %q", text, want)
	}
}

// TestRunStalledTextCountsReminders 整期停滞按退避重复提醒：首次不标次数，第 2 次起标出，最后一次说明之后不再提醒；
// 分钟数是实际静默时长，并提示中枢把退回后执行者在等的东西（期号、材料、决定）这一轮给出。
func TestRunStalledTextCountsReminders(t *testing.T) {
	r := roster{"editor": {OpenID: openEditor, Name: "主编"}}
	text := func(reminder int) string {
		o := domain.Outbox{EventType: domain.EvtRunStalled, TargetRole: "editor",
			PayloadJSON: fmt.Sprintf(`{"run_id":98,"hub_role":"editor","minutes":105,"pending":"08-公众号完整审核稿(returned)","reminder":%d,"max_reminders":4}`, reminder)}
		s, _ := render(o, r)
		return s
	}
	first := text(1)
	if strings.Contains(first, "次提醒") || !strings.Contains(first, "本期已 105 分钟没有任何人在动，还没走完：08-公众号完整审核稿(returned)") ||
		!strings.Contains(first, "这一轮就给出") {
		t.Fatalf("首次：%s", first)
	}
	if s := text(3); !strings.Contains(s, "（第 3 次提醒）") || strings.Contains(s, "最后一次") {
		t.Fatalf("中间：%s", s)
	}
	if s := text(4); !strings.Contains(s, "（第 4 次提醒，本次停滞最后一次；之后要有新动作才会再提醒）") {
		t.Fatalf("最后一次：%s", s)
	}
	// 旧 payload（没有 reminder 字段）照旧渲染。
	o := domain.Outbox{EventType: domain.EvtRunStalled, TargetRole: "editor",
		PayloadJSON: `{"run_id":44,"hub_role":"editor","minutes":15,"pending":"01-情报逐条(failed)"}`}
	if s, _ := render(o, r); !strings.Contains(s, "本期已 15 分钟没有任何人在动，还没走完") {
		t.Fatalf("旧 payload：%s", s)
	}
}
