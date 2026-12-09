package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/agent"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/commandsafety"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/cost"
	enginecontract "github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/gitservice"
	"github.com/ubpat16/coder/internal/observability"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/storage"
	"github.com/ubpat16/coder/internal/usage"
	"github.com/ubpat16/coder/internal/workspace"
)

// Options contains resolved, non-interactive inputs. Callers are responsible
// for selecting a model and persisting user configuration before construction.
type Options struct {
	Config        config.Config
	ConfigPath    string
	WorkspaceRoot string
	Version       string
}

// Runtime owns reusable application services and their process-level lifecycle.
// It deliberately has no dependency on Bubble Tea, terminal input, or UI state.
type Runtime struct {
	AppContext context.Context

	Config                    config.Config
	ConfigPath                string
	Version                   string
	Workspace                 *workspace.Workspace
	GitService                *gitservice.Service
	Sessions                  *session.Store
	SessionID                 string
	HasActiveSession          bool
	Approval                  *approval.Broker
	Activity                  *activity.Broker
	PlanEvents                <-chan session.PlanEvent
	Engine                    *agent.Engine
	Operations                *enginecontract.OperationManager
	Service                   enginecontract.EngineService
	agentProvider             *agentRuntimeHolder
	CostService               *cost.Service
	CostExportDir             string
	AutoDetectCommandProfiles bool

	telemetry        *observability.Provider
	appSpan          trace.Span
	cancelApp        context.CancelFunc
	unsubscribePlans func()
	usageRecorder    *storage.AsyncUsageRecorder
	usageDB          *storage.SQLiteUsageStore
	usageCapture     usage.Capture
	closeOnce        sync.Once
}

// New constructs the workspace-scoped runtime used by both interactive and
// headless hosts. It requires a resolved model; it never prompts on stdin.
func New(ctx context.Context, opts Options) (_ *Runtime, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.ConfigPath == "" {
		return nil, fmt.Errorf("configuration path is required")
	}
	if opts.WorkspaceRoot == "" {
		return nil, fmt.Errorf("workspace root is required")
	}

	telemetry, telemetryErr := observability.New(ctx, opts.Version)
	if telemetryErr != nil {
		slog.Warn("OpenTelemetry initialization failed; continuing without telemetry", "error_type", fmt.Sprintf("%T", telemetryErr))
		telemetry = observability.Disabled()
	}

	appContext, cancelApp := context.WithCancel(ctx)
	appContext, appSpan := telemetry.StartSpan(appContext, "coder.app.run")
	r := &Runtime{
		AppContext:                appContext,
		Config:                    opts.Config,
		ConfigPath:                opts.ConfigPath,
		Version:                   opts.Version,
		AutoDetectCommandProfiles: opts.Config.Workspace.AutoDetectCommandProfiles,
		telemetry:                 telemetry,
		appSpan:                   appSpan,
		cancelApp:                 cancelApp,
		agentProvider:             &agentRuntimeHolder{},
	}
	defer func() {
		if err != nil {
			r.Close(err)
			r = nil
		}
	}()

	w, err := workspace.New(opts.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	r.Workspace = w
	r.GitService = gitservice.New(w)

	// Resolve project profiles into runtime state after the user configuration
	// has been saved. A later workspace must run its own detection.
	r.Config.Workspace.AutoApproveCommandProfiles = commandsafety.ResolveProfiles(
		w.Root,
		r.Config.Workspace.AutoApproveCommandProfiles,
		r.Config.Workspace.AutoDetectCommandProfiles,
	)
	r.Config.Workspace.AutoDetectCommandProfiles = false

	sessionsDir, err := config.ExpandPath(r.Config.Sessions.Directory)
	if err != nil {
		return nil, fmt.Errorf("resolve sessions directory: %w", err)
	}
	store, err := session.NewStore(sessionsDir, w.Root)
	if err != nil {
		return nil, err
	}
	r.Sessions = store

	// Cost tracking is optional and best-effort. A local database or pricing
	// registry failure must never prevent Coder from starting or running tasks.
	configDir := filepath.Dir(opts.ConfigPath)
	pricingRegistry, pricingErr := cost.LoadRegistry(filepath.Join(configDir, "pricing.toml"))
	if pricingErr != nil {
		slog.Warn("model pricing registry unavailable; cloud usage will remain unpriced", "error_type", fmt.Sprintf("%T", pricingErr))
		pricingRegistry, _ = cost.NewRegistry(nil)
	}
	r.usageCapture = usage.Capture{Estimator: cost.NewCalculator(pricingRegistry)}
	usageDB, usageDBErr := storage.NewSQLiteUsageStore(filepath.Join(configDir, "usage.sqlite3"))
	if usageDBErr != nil {
		slog.Warn("cost tracking storage unavailable; continuing without usage persistence", "error_type", fmt.Sprintf("%T", usageDBErr))
	} else {
		r.usageDB = usageDB
		r.usageRecorder = storage.NewAsyncUsageRecorder(usageDB, 1024)
		r.usageCapture.Recorder = r.usageRecorder
		r.CostService = cost.NewService(usageDB, r.usageRecorder.Flush)
	}
	r.CostExportDir = filepath.Join(configDir, "exports")

	activeSession, hasActiveSession, err := store.ActiveSession()
	if err != nil {
		return nil, fmt.Errorf("find current session: %w", err)
	}
	if hasActiveSession {
		r.SessionID = activeSession.ID
	} else {
		r.SessionID, err = store.New(r.Config.Model.Provider + "/" + r.Config.Model.Model)
		if err != nil {
			return nil, fmt.Errorf("create session: %w", err)
		}
	}
	r.HasActiveSession = hasActiveSession

	r.Approval = approval.NewBroker()
	r.Activity = activity.NewBroker()
	r.PlanEvents, r.unsubscribePlans = store.SubscribePlanEvents()

	r.Engine, err = r.NewAgent(r.Config)
	if err != nil {
		return nil, fmt.Errorf(
			"initialize agent with model %q at %s: %w\n\nCheck that the model server is running, the model is loaded, the configured model ID is correct, and any enabled tool integrations are configured",
			r.Config.Model.Model, r.Config.Model.BaseURL, err,
		)
	}
	operationExecutor := &approvalBridgeExecutor{
		inner:  agentOperationExecutor{agent: r.agentProvider, activity: r.Activity, sessions: r.Sessions},
		broker: r.Approval,
	}
	r.Operations, err = enginecontract.NewOperationManager(
		appContext,
		store,
		operationExecutor,
		enginecontract.OperationManagerOptions{
			Reconciler: agentOperationReconciler{agent: r.agentProvider, sessions: store},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("initialize operation manager: %w", err)
	}
	operationExecutor.manager = r.Operations
	r.Service = newEngineService(r)
	return r, nil
}

// buildAgent prepares an agent against this runtime's shared workspace, stores,
// brokers, telemetry provider, and usage recorder without activating it. Model
// selection can validate a replacement before committing runtime configuration.
func (r *Runtime) buildAgent(cfg config.Config) (*agent.Engine, error) {
	if r == nil || r.Workspace == nil || r.Sessions == nil || r.Approval == nil || r.Activity == nil {
		return nil, fmt.Errorf("application runtime is not fully initialized")
	}
	return agent.NewWithGitService(
		cfg, r.Workspace, r.Approval, r.Activity,
		r.Sessions.HarnessDirectory(), r.Sessions, r.telemetry, r.GitService, r.usageCapture,
	)
}

// NewAgent creates and activates an agent against this runtime's shared
// workspace, stores, brokers, telemetry provider, and usage recorder.
func (r *Runtime) NewAgent(cfg config.Config) (*agent.Engine, error) {
	engine, err := r.buildAgent(cfg)
	if err != nil {
		return nil, err
	}
	r.Engine = engine
	if r.agentProvider != nil {
		r.agentProvider.Set(engine)
	}
	return engine, nil
}

// Close stops subscriptions and active work before draining usage persistence
// and shutting down telemetry. It is safe to call more than once.
func (r *Runtime) Close(runErr error) {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		if r.unsubscribePlans != nil {
			r.unsubscribePlans()
		}
		if runErr != nil && r.appSpan != nil {
			r.appSpan.SetAttributes(attribute.String("coder.outcome", "failed"))
			r.appSpan.SetStatus(codes.Error, "application run failed")
		} else if r.appSpan != nil {
			r.appSpan.SetAttributes(attribute.String("coder.outcome", "completed"))
		}
		if r.Operations != nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if closeErr := r.Operations.Close(closeCtx); closeErr != nil {
				slog.Warn("engine operation shutdown incomplete", "error_type", fmt.Sprintf("%T", closeErr))
			}
			closeCancel()
		}
		if r.cancelApp != nil {
			r.cancelApp()
		}
		if r.usageRecorder != nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 6*time.Second)
			closeErr := r.usageRecorder.Close(closeCtx)
			closeCancel()
			if closeErr != nil {
				slog.Warn("model usage recorder shutdown incomplete", "error_type", fmt.Sprintf("%T", closeErr))
			} else if r.usageDB != nil {
				if dbErr := r.usageDB.Close(); dbErr != nil {
					slog.Warn("model usage database close failed", "error_type", fmt.Sprintf("%T", dbErr))
				}
			}
		} else if r.usageDB != nil {
			if dbErr := r.usageDB.Close(); dbErr != nil {
				slog.Warn("model usage database close failed", "error_type", fmt.Sprintf("%T", dbErr))
			}
		}
		if r.appSpan != nil {
			r.appSpan.End()
		}
		if r.telemetry != nil {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if shutdownErr := r.telemetry.Shutdown(shutdownCtx); shutdownErr != nil {
				slog.Warn("OpenTelemetry shutdown failed", "error_type", fmt.Sprintf("%T", shutdownErr))
			}
			shutdownCancel()
		}
	})
}
