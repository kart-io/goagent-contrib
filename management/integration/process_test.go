package integration_test

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kart-io/goagent/builder"
	"github.com/kart-io/goagent/codec/json"
	"github.com/kart-io/goagent/constants"
	"github.com/kart-io/goagent/core/durable"
	coreSession "github.com/kart-io/goagent/core/session"
	"github.com/kart-io/goagent/interfaces"
	"github.com/kart-io/goagent/llm"
	mg "github.com/kart-io/goagent/management"
	"github.com/kart-io/goagent/management/adapters"
	"github.com/kart-io/goagent/tools"
	"github.com/stretchr/testify/require"
	"os"
	"os/exec"
	"os/signal"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type persistentModel struct {
	*scriptModel
	pool   *pgxpool.Pool
	tenant string
}

func (m persistentModel) CompleteToolsStream(ctx context.Context, r *llm.CompletionRequest, ts []interfaces.Tool) (<-chan *llm.StreamChunk, error) {
	if _, e := m.pool.Exec(ctx, `INSERT INTO mg_case_counters VALUES($1,'model',1) ON CONFLICT(tenant,kind) DO UPDATE SET n=mg_case_counters.n+1`, m.tenant); e != nil {
		return nil, e
	}
	return m.scriptModel.CompleteToolsStream(ctx, r, ts)
}

// onceTool 声明有副作用：goagent v0.60.0 起默认策略的工具崩溃后会被重跑，只有 MaxAttempts 1 才交宿主核对。
type onceTool struct{ *tools.BaseTool }

func (onceTool) DurableOperationPolicy() durable.OperationPolicy {
	return durable.OperationPolicy{MaxAttempts: 1}
}

func processFactory(pool *pgxpool.Pool, tenant string) mg.Factory {
	return adapters.NativeFactory{Check: func(context.Context, mg.Version) error { return nil }, BuildAgent: func(ctx context.Context, v mg.Version, r mg.Resources, ap tools.Approver) (builder.Spec, func(context.Context) error, error) {
		reg := tools.NewRegistry()
		e := reg.Register(onceTool{tools.NewBaseTool("refund", "退款", `{"type":"object"}`, func(ctx context.Context, in *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
			_, e := pool.Exec(ctx, `INSERT INTO mg_case_counters VALUES($1,'effect',1) ON CONFLICT(tenant,kind) DO UPDATE SET n=mg_case_counters.n+1`, tenant)
			if e == nil && os.Getenv("MG_FAULT_STAGE") == "effect_after_apply" {
				os.Exit(42)
			}
			return &interfaces.ToolOutput{Success: e == nil, Result: "退款完成"}, e
		})})
		if e != nil {
			return builder.Spec{}, nil, e
		}
		d, e := tools.NewDispatcher(reg, tools.DispatchConfig{Pipeline: &tools.Pipeline{Pre: []tools.PreRule{{Spec: tools.HookSpec{Name: "refund-approval"}, Hook: func(context.Context, *tools.Call) (tools.PreDecision, error) {
			return tools.PreDecision{Kind: tools.PreAsk}, nil
		}}}, Approver: ap}})
		if e != nil {
			return builder.Spec{}, nil, e
		}
		var requests atomic.Int32
		model := persistentModel{&scriptModel{requests: &requests, version: v.Version}, pool, tenant}
		return builder.Spec{Client: model, Tools: d.Tools(), Loop: builder.LoopConfig{MaxIterations: 4}}, nil, nil
	}}
}
func TestRecoveryChild(t *testing.T) {
	tenant := os.Getenv("MG_RECOVERY_TENANT")
	if tenant == "" {
		return
	}
	f := setup(t, nil)
	cfg := f.cfg
	stage := os.Getenv("MG_FAULT_STAGE")
	if stage != "" {
		cfg.Sessions = crashBoundaryStore{Store: cfg.Sessions, stage: stage}
		cfg.Store = crashManagementStore{Store: cfg.Store, stage: stage}
	}
	if stage == "outbox" || stage == "outbox_resume" {
		cfg.Delivery = crashOutboxSink{f: f, crash: stage == "outbox"}
	}
	if os.Getenv("MG_CRASH_AFTER_FORK") == "1" {
		cfg.Sessions = crashForkStore{cfg.Sessions}
	}
	cfg.Factories = map[string]mg.Factory{"test": processFactory(f.pool, tenant)}
	s, e := mg.New(cfg)
	require.NoError(t, e)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if stage == "admission" {
		_, err := s.SubmitTask(ctx, mg.Actor{TenantID: tenant, Subject: "验收操作人"}, mg.SubmitTaskRequest{IdempotencyKey: os.Getenv("MG_BOOTSTRAP_KEY"), SessionID: os.Getenv("MG_BOOTSTRAP_SESSION"), Input: json.RawMessage(`"断点退款"`)})
		require.NoError(t, err)
		os.Exit(42)
	}
	if stage == "outbox" || stage == "outbox_resume" {
		require.NoError(t, mg.NewOutboxDispatcher(s).Run(ctx))
		return
	}
	require.NoError(t, mg.NewWorker(s).Run(ctx))
}

type crashForkStore struct{ coreSession.Store }

func (s crashForkStore) Fork(ctx context.Context, src, dst string, seq int64) error {
	if e := s.Store.Fork(ctx, src, dst, seq); e != nil {
		return e
	}
	os.Exit(42)
	return nil
}

func TestForkCrashAfterLogCopy(t *testing.T) {
	f := setup(t, nil)
	a, _ := f.agent(t)
	se, e := f.s.CreateSession(f.ctx, f.actor, mg.CreateSessionRequest{IdempotencyKey: uuid.NewString(), AgentID: a.ID})
	require.NoError(t, e)
	binary, e := os.Executable()
	require.NoError(t, e)
	start := func(crash bool) *exec.Cmd {
		cmd := exec.Command(binary, "-test.run=^TestRecoveryChild$", "-test.timeout=40s")
		flag := ""
		if crash {
			flag = "1"
		}
		cmd.Env = append(os.Environ(), "MG_RECOVERY_TENANT="+f.actor.TenantID, "MG_RECOVERY_SCHEMA="+f.schema, "MG_CRASH_AFTER_FORK="+flag)
		require.NoError(t, cmd.Start())
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		return cmd
	}
	first := start(false)
	require.Eventually(t, func() bool {
		v, e := f.s.GetSession(f.ctx, f.actor, se.ID)
		se = v
		return e == nil && se.Status == "ready"
	}, 8*time.Second, 20*time.Millisecond)
	require.NoError(t, first.Process.Signal(os.Interrupt))
	require.NoError(t, first.Wait())
	startEvent, e := coreSession.NewEvent(constants.SessionEventTurnStart, coreSession.TurnStart{Input: "导入会话", ExecutionKey: "imported-turn"})
	require.NoError(t, e)
	endEvent, e := coreSession.NewEvent(constants.SessionEventTurnEnd, coreSession.TurnEnd{Answer: "已完成"})
	require.NoError(t, e)
	events, e := f.cfg.Sessions.Read(f.ctx, se.LogID, 0)
	require.NoError(t, e)
	_, e = f.cfg.Sessions.Append(f.ctx, se.LogID, coreSession.LastSeq(events), startEvent, endEvent)
	require.NoError(t, e)
	branch, e := f.s.ForkSession(f.ctx, f.actor, mg.ForkSessionRequest{IdempotencyKey: uuid.NewString(), SessionID: se.ID, ExpectedRevision: se.Revision})
	require.NoError(t, e)
	crashed := start(true)
	require.Error(t, crashed.Wait())
	require.Equal(t, 42, crashed.ProcessState.ExitCode())
	status, e := f.s.GetSession(f.ctx, f.actor, branch.ID)
	require.NoError(t, e)
	require.Equal(t, "preparing", status.Status)
	copied, e := f.cfg.Sessions.Read(f.ctx, branch.LogID, 0)
	require.NoError(t, e)
	require.NotEmpty(t, copied)
	cfg := f.cfg
	cfg.ConfirmWorkerStopped = func(context.Context, string, int64) error {
		if crashed.ProcessState == nil {
			return mg.ErrManagementBusy
		}
		return nil
	}
	f.s, e = mg.New(cfg)
	require.NoError(t, e)
	doc, e := f.store.Get(f.ctx, "workers", "__system", "default")
	require.NoError(t, e)
	var owner mg.WorkerOwner
	require.NoError(t, json.Unmarshal(doc.Data, &owner))
	require.NoError(t, f.s.RecoverWorkerSlot(f.ctx, f.actor, owner.OwnerID, owner.Generation, "Fork复制完成后旧进程已经退出"))
	next := start(false)
	require.Eventually(t, func() bool { v, e := f.s.GetSession(f.ctx, f.actor, branch.ID); return e == nil && v.Status == "ready" }, 12*time.Second, 20*time.Millisecond)
	require.NoError(t, next.Process.Signal(os.Interrupt))
	require.NoError(t, next.Wait())
	after, e := f.cfg.Sessions.Read(f.ctx, branch.LogID, 0)
	require.NoError(t, e)
	require.Equal(t, copied, after)
}
func TestApprovalSurvivesProcessKillAndRestart(t *testing.T) {
	f := setup(t, nil)
	_, e := f.pool.Exec(f.ctx, `CREATE TABLE IF NOT EXISTS mg_case_counters(tenant text,kind text,n integer,PRIMARY KEY(tenant,kind))`)
	require.NoError(t, e)
	a, _ := f.agent(t)
	se, e := f.s.CreateSession(f.ctx, f.actor, mg.CreateSessionRequest{IdempotencyKey: uuid.NewString(), AgentID: a.ID})
	require.NoError(t, e)
	binary, e := os.Executable()
	require.NoError(t, e)
	start := func() *exec.Cmd {
		cmd := exec.Command(binary, "-test.run=^TestRecoveryChild$", "-test.timeout=40s")
		cmd.Env = append(os.Environ(), "MG_RECOVERY_TENANT="+f.actor.TenantID, "MG_RECOVERY_SCHEMA="+f.schema)
		require.NoError(t, cmd.Start())
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		return cmd
	}
	child := start()
	require.Eventually(t, func() bool { v, e := f.s.GetSession(f.ctx, f.actor, se.ID); return e == nil && v.Status == "ready" }, 8*time.Second, 20*time.Millisecond)
	task, e := f.s.SubmitTask(f.ctx, f.actor, mg.SubmitTaskRequest{IdempotencyKey: uuid.NewString(), SessionID: se.ID, Input: json.RawMessage(`"跨进程审核退款"`)})
	require.NoError(t, e)
	var ap mg.Approval
	require.Eventually(t, func() bool {
		p, e := f.s.ListApprovals(f.ctx, f.actor, mg.Query{TaskID: task.ID, Statuses: []string{"pending"}})
		if e == nil && len(p.Items) == 1 {
			ap = p.Items[0]
			return true
		}
		return false
	}, 8*time.Second, 20*time.Millisecond)
	require.NoError(t, child.Process.Kill())
	require.Error(t, child.Wait())
	cfg := f.cfg
	cfg.ConfirmWorkerStopped = func(context.Context, string, int64) error {
		if child.ProcessState == nil {
			return mg.ErrManagementBusy
		}
		return nil
	}
	f.s, e = mg.New(cfg)
	require.NoError(t, e)
	doc, e := f.store.Get(f.ctx, "workers", "__system", "default")
	require.NoError(t, e)
	var owner mg.WorkerOwner
	require.NoError(t, json.Unmarshal(doc.Data, &owner))
	require.NoError(t, f.s.RecoverWorkerSlot(f.ctx, f.actor, owner.OwnerID, owner.Generation, "已回收被终止的旧进程"))
	_, e = f.s.DecideApproval(f.ctx, f.actor, mg.DecisionRequest{IdempotencyKey: uuid.NewString(), ApprovalID: ap.ID, ExpectedRevision: ap.Revision, Decision: "approve", Reason: "宕机后批准"})
	require.NoError(t, e)
	next := start()
	require.Eventually(t, func() bool { v, e := f.s.GetTask(f.ctx, f.actor, task.ID); return e == nil && v.State == mg.Succeeded }, 12*time.Second, 20*time.Millisecond)
	require.NoError(t, next.Process.Signal(os.Interrupt))
	require.NoError(t, next.Wait())
	var model, effect int
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT n FROM mg_case_counters WHERE tenant=$1 AND kind='model'`, f.actor.TenantID).Scan(&model))
	require.NoError(t, f.pool.QueryRow(f.ctx, `SELECT n FROM mg_case_counters WHERE tenant=$1 AND kind='effect'`, f.actor.TenantID).Scan(&effect))
	require.Equal(t, 2, model, "恢复不重复请求已完成的模型步骤")
	require.Equal(t, 1, effect, "恢复只执行一次退款")
}
