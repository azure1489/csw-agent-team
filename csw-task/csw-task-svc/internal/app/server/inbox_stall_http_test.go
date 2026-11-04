package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/domain"
	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/engine"
)

// TestInboxStalledRuns 中枢收件箱的 stalled_runs：退回任务记在执行者名下，派工 / 待审 / 失败 / 我的任务四个队列都看不到它。
// 11-04 r98 主编退回 08 等期号，之后定时推进每轮只看到别的旧失败任务，整期停了 3 小时。
func TestInboxStalledRuns(t *testing.T) {
	ts, st, eng, mint := setupHTTP(t)
	ctx := context.Background()
	editorTok, collectorTok := mint("editor"), mint("collector")
	editor, _ := st.Q().ActiveAgentByRole(ctx, "editor")
	editorRole, _ := st.Q().GetRole(ctx, "editor")
	collector, _ := st.Q().ActiveAgentByRole(ctx, "collector")
	res, err := eng.Trigger(ctx, editor, editorRole, "daily_news", "2026-11-04", "", "")
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	runID := res.Run.ID
	var collectID int64
	for _, tk := range res.Tasks {
		if tk.StageCode == "collect" {
			collectID = tk.ID
		}
	}
	if _, err := eng.Dispatch(ctx, editor, editorRole, collectID, "采", nil); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if _, err := eng.Ack(ctx, collector, collectID); err != nil {
		t.Fatalf("ack: %v", err)
	}
	d, err := eng.Submit(ctx, collector, collectID, engine.SubmitInput{DocType: "资讯包", DownloadURL: "http://x/files/c", SelfCheck: "ok"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := eng.Review(ctx, editor, editorRole, d.ID, engine.ReviewInput{
		Verdict: domain.VerdictReject, ReturnDirection: "只补经 Van 确认的期号", ReturnLocation: "标题",
	}); err != nil {
		t.Fatalf("reject: %v", err)
	}

	stalled := func(tok string) []any {
		t.Helper()
		code, out := httpJSON(t, http.MethodGet, ts.URL+"/api/v1/me/inbox", tok, nil, "")
		if code != http.StatusOK {
			t.Fatalf("inbox: %d %v", code, out)
		}
		sr, ok := out["stalled_runs"].([]any)
		if !ok {
			t.Fatalf("inbox 缺 stalled_runs：%v", out)
		}
		return sr
	}
	// 刚退回：还没到停滞阈值。
	if sr := stalled(editorTok); len(sr) != 0 {
		t.Fatalf("刚退回不算停滞：%v", sr)
	}

	// 退回之后 40 分钟没人动。
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE events SET created_at = strftime('%Y-%m-%dT%H:%M:%SZ','now','-40 minutes') WHERE run_id=?`, runID); err != nil {
		t.Fatal(err)
	}
	sr := stalled(editorTok)
	if len(sr) != 1 {
		t.Fatalf("中枢应看到停滞的 run：%v", sr)
	}
	run := sr[0].(map[string]any)
	if run["run_id"] != float64(runID) || run["reminders"] != float64(0) {
		t.Fatalf("停滞 run：%v", run)
	}
	if m, _ := run["quiet_minutes"].(float64); m < 39 || m > 41 {
		t.Fatalf("quiet_minutes：%v", run["quiet_minutes"])
	}
	pending := run["pending"].([]any)
	if len(pending) != 1 {
		t.Fatalf("只列卡点，不列被它挡住的下游：%v", pending)
	}
	p := pending[0].(map[string]any)
	if p["task_id"] != float64(collectID) || p["status"] != "returned" || p["role_code"] != "collector" ||
		p["return_direction"] != "只补经 Van 确认的期号" || p["return_location"] != "标题" {
		t.Fatalf("卡点要带退回方向与位置：%v", p)
	}
	// 只给中枢看。
	if sr := stalled(collectorTok); len(sr) != 0 {
		t.Fatalf("非中枢不该看到 stalled_runs：%v", sr)
	}
}
