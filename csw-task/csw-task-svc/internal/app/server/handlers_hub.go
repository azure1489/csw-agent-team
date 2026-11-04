package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/domain"
	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/engine"
	"github.com/azure1489/csw-agent-team/csw-task-svc/internal/store/sqlite"
)

// GET /me/inbox —— 中枢聚合：派工队列 + 审核队列 + 我的（合流）任务
func (s *Server) handleInbox(c *gin.Context) {
	agent, role := mwAgent(c)
	ctx := c.Request.Context()
	q := s.store.Q()

	// run → workflow 缓存（判定我是否该 run 的中枢）。
	wfCache := map[int64]domain.Workflow{}
	wfOf := func(runID int64) (domain.Workflow, bool) {
		if w, ok := wfCache[runID]; ok {
			return w, true
		}
		run, err := q.GetRun(ctx, runID)
		if err != nil {
			return domain.Workflow{}, false
		}
		w, err := q.GetWorkflow(ctx, run.WorkflowID)
		if err != nil {
			return domain.Workflow{}, false
		}
		wfCache[runID] = w
		return w, true
	}

	// 派工队列：ready 任务，且我是该 run 的中枢。
	ready, err := q.ListReadyTasks(ctx)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	dispatchQueue := make([]taskDTO, 0)
	for _, t := range ready {
		if w, ok := wfOf(t.RunID); ok && w.HubRoleCode == role.Code {
			dispatchQueue = append(dispatchQueue, toTaskDTO(t))
		}
	}

	// 审核队列：待审交付物的下一道闸由我审（普通闸=我的角色；人工闸=我是中枢）。
	pending, err := q.ListPendingReviews(ctx)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	reviewQueue := make([]gin.H, 0)
	for _, p := range pending {
		mine := false
		if p.RelayedByHub {
			if w, ok := wfOf(p.RunID); ok && w.HubRoleCode == role.Code {
				mine = true
			}
		} else if p.ReviewerRole == role.Code {
			mine = true
		}
		if mine {
			reviewQueue = append(reviewQueue, gin.H{
				"deliverable_id": p.DeliverableID, "task_id": p.TaskID, "run_id": p.RunID,
				"stage_name": p.StageName, "version": p.Version, "next_gate": p.NextGate,
				"reviewer_role": p.ReviewerRole, "relayed_by_hub": p.RelayedByHub, "gate_name": p.GateName,
			})
		}
	}

	// 失败队列：执行者报告无法完成、等中枢重开或取消的任务。
	failed, err := q.ListActiveRunTasksByStatus(ctx, domain.TaskFailed)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	failedQueue := make([]taskDTO, 0)
	for _, t := range failed {
		if w, ok := wfOf(t.RunID); ok && w.HubRoleCode == role.Code {
			failedQueue = append(failedQueue, toTaskDTO(t))
		}
	}

	// 我的任务（含合流自产）：assignee=我且未完成。
	mine, err := q.ListMyTasks(ctx, agent.ID, true)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	myTasks := make([]taskDTO, 0, len(mine))
	for _, t := range mine {
		myTasks = append(myTasks, toTaskDTO(t))
	}

	// 整期停滞：我是中枢的 run 已无人在动、还没走完。退回任务记在执行者名下，上面四个队列都看不到它——
	// 11-04 r98 主编退回等期号后，定时推进每轮都只看到旧的失败任务，整期停了 3 小时。
	stalls, err := q.ListRunStalls(ctx)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	stalledRuns := make([]gin.H, 0)
	for _, st := range stalls {
		if w, ok := wfOf(st.Run.ID); !ok || w.HubRoleCode != role.Code {
			continue
		}
		pending, err := stallPending(ctx, q, st.Run.ID)
		if err != nil {
			s.renderErr(c, err)
			return
		}
		stalledRuns = append(stalledRuns, gin.H{
			"run_id": st.Run.ID, "subject": st.Run.Subject, "quiet_minutes": st.QuietMinutes,
			"reminders": st.Reminders, "pending": pending,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"dispatch_queue": dispatchQueue,
		"review_queue":   reviewQueue,
		"failed_queue":   failedQueue,
		"my_tasks":       myTasks,
		"stalled_runs":   stalledRuns,
	})
}

// stallPending 停滞 run 的卡点：就绪 / 失败 / 需返工的任务，各附原因（退回的方向与位置、失败原因）；
// 都没有才列阻塞的（例如合流在等条目、等中枢 close）。阻塞的通常只是卡点的下游，一并列出只会淹没卡点。
func stallPending(ctx context.Context, q *sqlite.Queries, runID int64) ([]gin.H, error) {
	tasks, err := q.ListRunPendingTasks(ctx, runID)
	if err != nil {
		return nil, err
	}
	actionable := make([]domain.Task, 0, len(tasks))
	for _, t := range tasks {
		if t.Status != domain.TaskBlocked {
			actionable = append(actionable, t)
		}
	}
	if len(actionable) > 0 {
		tasks = actionable
	}
	out := make([]gin.H, 0, len(tasks))
	for _, t := range tasks {
		h := gin.H{"task_id": t.ID, "stage_name": t.StageName, "item_key": t.ItemKey,
			"status": t.Status, "role_code": t.RoleCode}
		switch t.Status {
		case domain.TaskFailed:
			h["reason"] = t.FailReason
		case domain.TaskReturned:
			dir, loc, err := q.LatestReturn(ctx, t.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			h["return_direction"], h["return_location"] = dir, loc
		}
		out = append(out, h)
	}
	return out, nil
}

type dispatchReq struct {
	EditorNote string `json:"editor_note"`
	Upstreams  []struct {
		Label      string `json:"label"`
		URL        string `json:"url" binding:"required"`
		UpstreamID *int64 `json:"upstream_id"`
	} `json:"upstreams"`
}

// POST /tasks/:id/dispatch —— 中枢派工
func (s *Server) handleDispatch(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		s.renderErr(c, err)
		return
	}
	var req dispatchReq
	if err := c.ShouldBindJSON(&req); err != nil {
		s.renderErr(c, domain.BadRequest("bad_body", "请求体非法："+err.Error()))
		return
	}
	agent, role := mwAgent(c)

	var ups []engine.UpstreamInput
	for _, u := range req.Upstreams {
		ups = append(ups, engine.UpstreamInput{Label: u.Label, URL: u.URL, UpstreamID: u.UpstreamID})
	}

	res, err := s.eng.Dispatch(c.Request.Context(), agent, role, id, req.EditorNote, ups)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"dispatch": toDeliverableDTO(res.Dispatch, res.Upstreams)})
}

type reviewReq struct {
	Verdict         string   `json:"verdict" binding:"required"`
	Comment         string   `json:"comment"`
	ReturnDirection string   `json:"return_direction"`
	ReturnLocation  string   `json:"return_location"`
	DecisionType    string   `json:"decision_type"`
	SourceQuote     string   `json:"source_quote"` // Van 原话（人工闸必填，或 comment 以「Van：」开头）
	Items           []string `json:"items"`        // 条目范围
	ExpectedVersion *int     `json:"expected_version"`
}

// POST /deliverables/:id/reviews —— 审核（按闸推进；人工闸代录）
func (s *Server) handleReview(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		s.renderErr(c, err)
		return
	}
	var req reviewReq
	if err := c.ShouldBindJSON(&req); err != nil {
		s.renderErr(c, domain.BadRequest("bad_body", "请求体非法："+err.Error()))
		return
	}
	agent, role := mwAgent(c)

	in := engine.ReviewInput{
		Verdict:         domain.Verdict(req.Verdict),
		Comment:         req.Comment,
		ReturnDirection: req.ReturnDirection,
		ReturnLocation:  req.ReturnLocation,
		DecisionType:    req.DecisionType,
		SourceQuote:     req.SourceQuote,
		ExpectedVersion: req.ExpectedVersion,
	}
	if len(req.Items) > 0 {
		b, _ := json.Marshal(req.Items)
		in.ItemsJSON = string(b)
	}
	res, err := s.eng.Review(c.Request.Context(), agent, role, id, in)
	if err != nil {
		s.renderErr(c, err)
		return
	}
	ups, _ := s.store.Q().ListUpstreams(c.Request.Context(), res.Deliverable.ID)
	c.JSON(http.StatusOK, gin.H{
		"deliverable": toDeliverableDTO(res.Deliverable, ups),
		"task_status": string(res.TaskStatus),
		"gate_passed": res.GatePassed,
		"final":       res.Final,
	})
}
