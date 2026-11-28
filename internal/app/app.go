package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/agent"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/commandsafety"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/cost"
	"github.com/ubpat16/coder/internal/model"
	"github.com/ubpat16/coder/internal/observability"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/storage"
	"github.com/ubpat16/coder/internal/tui"
	"github.com/ubpat16/coder/internal/usage"
	"github.com/ubpat16/coder/internal/workspace"
)

type Options struct {
	ConfigPath  string
	Provider    string
	Model       string
	BaseURL     string
	APIKeyEnv   string
	SelectModel bool
	Version     string
}

func Run(ctx context.Context, opts Options) (runErr error) {
	restoreLogging, err := configureLogging()
	if err != nil {
		return fmt.Errorf("configure file logging: %w", err)
	}
	defer func() {
		if closeErr := restoreLogging(); closeErr != nil {
			// The interactive session has ended; the default logger is restored,
			// so this cleanup diagnostic cannot interfere with the TUI.
			fmt.Fprintln(os.Stderr, "coder: close log file:", closeErr)
		}
	}()

	telemetry, telemetryErr := observability.New(ctx, opts.Version)
	if telemetryErr != nil {
		slog.Warn("OpenTelemetry initialization failed; continuing without telemetry", "error_type", fmt.Sprintf("%T", telemetryErr))
		telemetry = observability.Disabled()
	}
	shutdownTelemetry := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if shutdownErr := telemetry.Shutdown(shutdownCtx); shutdownErr != nil {
			slog.Warn("OpenTelemetry shutdown failed", "error_type", fmt.Sprintf("%T", shutdownErr))
		}
	}
	defer shutdownTelemetry()

	appContext, cancelApp := context.WithCancel(ctx)
	ctx, appSpan := telemetry.StartSpan(appContext, "coder.app.run")
	defer func() {
		if runErr != nil {
			appSpan.SetAttributes(attribute.String("coder.outcome", "failed"))
			appSpan.SetStatus(codes.Error, "application run failed")
		} else {
			appSpan.SetAttributes(attribute.String("coder.outcome", "completed"))
		}
		cancelApp()
		appSpan.End()
	}()

	cfg, configPath, err := loadConfig(opts.ConfigPath)
	if err != nil {
		return err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get current directory: %w", err)
	}
	workspaceRoot := cfg.Workspace.Root
	if !isAbsolute(workspaceRoot) {
		workspaceRoot = join(cwd, workspaceRoot)
	}
	w, err := workspace.New(workspaceRoot)
	if err != nil {
		return err
	}

	available := discoverModels(ctx)
	cfg, err = chooseModel(cfg, opts, available, configPath)
	if err != nil {
		return err
	}
	if err := config.Save(configPath, cfg); err != nil {
		return fmt.Errorf("save configuration: %w", err)
	}

	// Resolve project command profiles after saving user configuration so the
	// detected workspace result is runtime state, not persisted as a manual
	// override for the next project opened by Coder.
	autoDetectCommandProfiles := cfg.Workspace.AutoDetectCommandProfiles
	cfg.Workspace.AutoApproveCommandProfiles = commandsafety.ResolveProfiles(
		w.Root, cfg.Workspace.AutoApproveCommandProfiles, autoDetectCommandProfiles,
	)
	// The active list is now resolved for this workspace. Mark this runtime
	// copy as manual so agent/tool construction does not repeat the scan.
	cfg.Workspace.AutoDetectCommandProfiles = false

	sessionsDir, err := config.ExpandPath(cfg.Sessions.Directory)
	if err != nil {
		return fmt.Errorf("resolve sessions directory: %w", err)
	}
	store, err := session.NewStore(sessionsDir, w.Root)
	if err != nil {
		return err
	}

	// Cost tracking is optional and best-effort. A local database or pricing
	// registry failure must never prevent Coder from starting or running tasks.
	configDir := filepath.Dir(configPath)
	pricingRegistry, pricingErr := cost.LoadRegistry(filepath.Join(configDir, "pricing.toml"))
	if pricingErr != nil {
		slog.Warn("model pricing registry unavailable; cloud usage will remain unpriced", "error_type", fmt.Sprintf("%T", pricingErr))
		pricingRegistry, _ = cost.NewRegistry(nil)
	}
	usageCapture := usage.Capture{Estimator: cost.NewCalculator(pricingRegistry)}
	var costService *cost.Service
	usageDB, usageDBErr := storage.NewSQLiteUsageStore(filepath.Join(configDir, "usage.sqlite3"))
	if usageDBErr != nil {
		slog.Warn("cost tracking storage unavailable; continuing without usage persistence", "error_type", fmt.Sprintf("%T", usageDBErr))
	} else {
		usageRecorder := storage.NewAsyncUsageRecorder(usageDB, 1024)
		usageCapture.Recorder = usageRecorder
		costService = cost.NewService(usageDB, usageRecorder.Flush)
		defer func() {
			// Stop any remaining provider work before closing the recorder queue.
			cancelApp()
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer closeCancel()
			if closeErr := usageRecorder.Close(closeCtx); closeErr != nil {
				slog.Warn("model usage recorder shutdown incomplete", "error_type", fmt.Sprintf("%T", closeErr))
				// Do not close a database connection that the worker may still be
				// using. Process shutdown will reclaim it if the queue did not drain.
				return
			}
			if closeErr := usageDB.Close(); closeErr != nil {
				slog.Warn("model usage database close failed", "error_type", fmt.Sprintf("%T", closeErr))
			}
		}()
	}
	activeSession, hasActiveSession, err := store.ActiveSession()
	if err != nil {
		return fmt.Errorf("find current session: %w", err)
	}
	sessionID := ""
	if hasActiveSession {
		sessionID = activeSession.ID
	} else {
		sessionID, err = store.New(cfg.Model.Provider + "/" + cfg.Model.Model)
		if err != nil {
			return fmt.Errorf("create session: %w", err)
		}
	}

	broker := approval.NewBroker()
	activityBroker := activity.NewBroker()
	planEvents, unsubscribePlanEvents := store.SubscribePlanEvents()
	defer unsubscribePlanEvents()
	engine, err := agent.New(cfg, w, broker, activityBroker, store.HarnessDirectory(), store, telemetry, usageCapture)
	if err != nil {
		return fmt.Errorf("initialize agent with model %q at %s: %w\n\nCheck that the model server is running, the model is loaded, the configured model ID is correct, and any enabled tool integrations are configured", cfg.Model.Model, cfg.Model.BaseURL, err)
	}

	switcher := func(provider, modelID string) (tui.ChatEngine, error) {
		next := cfg
		next.Model.Provider = normalizeProvider(provider)
		next.Model.Model = modelID
		switch next.Model.Provider {
		case "lm_studio":
			next.Model.BaseURL = "http://localhost:1234/v1"
		case "ollama":
			next.Model.BaseURL = "http://localhost:11434/v1"
		case "openai":
			next.Model.BaseURL = "https://api.openai.com/v1"
		case "openai_compatible":
			// Keep the configured custom endpoint.
		default:
			return nil, fmt.Errorf("unsupported provider %q", provider)
		}
		return agent.New(next, w, broker, activityBroker, store.HarnessDirectory(), store, telemetry, usageCapture)
	}

	availableLabels := make([]string, 0, len(available))
	for _, item := range available {
		availableLabels = append(availableLabels, item.Provider+" / "+item.ID)
	}
	program := tea.NewProgram(tui.New(tui.Options{
		AppContext: ctx,
		Engine:     engine, Broker: broker, Activity: activityBroker, PlanEvents: planEvents, Sessions: store, SessionID: sessionID,
		Workspace: w.Root, Provider: cfg.Model.Provider, Model: cfg.Model.Model,
		ResumeAvailable: hasActiveSession,
		ConfigPath:      configPath, Available: availableLabels, SwitchModel: switcher,
		Planning: cfg.Agent.Planning == "automatic", AutoApproveFileMutations: cfg.Workspace.AutoApproveFileMutations,
		ApprovalPolicy:             cfg.Workspace.EffectiveApprovalPolicy(),
		AutoApproveSafeCommands:    cfg.Workspace.AutoApproveSafeCommands,
		AutoApproveCommandCount:    len(cfg.Workspace.AutoApproveCommandAllowlist),
		AutoApproveCommandProfiles: append([]string(nil), cfg.Workspace.AutoApproveCommandProfiles...),
		AutoDetectCommandProfiles:  autoDetectCommandProfiles,
		Verbose:                    cfg.TUI.Verbose,
		CompactToolActivity:        cfg.TUI.CompactToolActivity,
		NotificationsEnabled:       cfg.TUI.Notifications,
		Theme:                      cfg.TUI.Theme,
		CostService:                costService,
		CostExportDir:              filepath.Join(configDir, "exports"),
	}), tea.WithContext(ctx))
	if _, err := program.Run(); err != nil {
		return fmt.Errorf("run terminal interface: %w", err)
	}
	return nil
}

func loadConfig(path string) (config.Config, string, error) {
	if path == "" {
		var err error
		path, err = config.DefaultPath()
		if err != nil {
			return config.Config{}, "", err
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, "", err
	}
	return cfg, path, nil
}

func discoverModels(ctx context.Context) []model.ModelInfo {
	// Bound discovery separately for each local server so an offline provider
	// cannot delay startup indefinitely.
	return model.DiscoverLocal(ctx, 1500*time.Millisecond)
}

func chooseModel(cfg config.Config, opts Options, discovered []model.ModelInfo, configPath string) (config.Config, error) {
	// CLI values take precedence over the persisted TOML configuration.
	// APIKeyEnv names a variable only; the credential itself is read by the
	// provider at connection time and is never copied into Coder's config.
	if apiKeyEnv := strings.TrimSpace(opts.APIKeyEnv); apiKeyEnv != "" {
		cfg.Model.APIKeyEnv = apiKeyEnv
		// An explicit environment-source override takes precedence over a
		// directly configured key, which resolveAPIKey would otherwise prefer.
		cfg.Model.APIKey = ""
	}
	if strings.TrimSpace(opts.Provider) != "" {
		previousProvider := cfg.Model.Provider
		cfg.Model.Provider = normalizeProvider(opts.Provider)
		if cfg.Model.Provider == "openai" && previousProvider != "openai" && strings.TrimSpace(cfg.Model.APIKey) == "lm-studio" {
			cfg.Model.APIKey = ""
		}
		if strings.TrimSpace(opts.BaseURL) == "" {
			if cfg.Model.Provider == "openai_compatible" && previousProvider != "openai_compatible" {
				cfg.Model.BaseURL = ""
			} else {
				cfg = applyProviderDefault(cfg)
			}
		}
	}
	if strings.TrimSpace(opts.BaseURL) != "" {
		cfg.Model.BaseURL = strings.TrimSpace(opts.BaseURL)
	}
	if strings.TrimSpace(opts.Model) != "" {
		cfg.Model.Model = strings.TrimSpace(opts.Model)
		return cfg, ensureProviderURL(cfg)
	}
	if len(discovered) == 0 && cfg.Model.Model != "" && !opts.SelectModel {
		return cfg, nil
	}
	if !stdinIsTerminal() {
		return cfg, fmt.Errorf("no model selected and stdin is not interactive; configure model.model in %s or pass --provider and --model", configPath)
	}

	reader := bufio.NewReader(os.Stdin)
	if len(discovered) == 0 {
		return promptForModel(reader, cfg, configPath, opts.BaseURL != "")
	}

	fmt.Println("\nDiscovered local models:")
	for i, item := range discovered {
		fmt.Printf("  %d) %-12s %s\n", i+1, item.Provider, item.ID)
	}
	if cfg.Model.Model != "" && !opts.SelectModel {
		fmt.Printf("\nConfigured model: %s / %s\n", cfg.Model.Provider, cfg.Model.Model)
		fmt.Print("Press Enter to keep it, or enter a model number to switch: ")
	} else {
		fmt.Print("\nSelect a model number (or 0 to enter a model manually): ")
	}

	choice, err := readLine(reader)
	if err != nil {
		return cfg, fmt.Errorf("read model selection: %w", err)
	}
	if choice == "" && cfg.Model.Model != "" && !opts.SelectModel {
		return cfg, nil
	}
	if choice == "" {
		return promptForModel(reader, cfg, configPath, opts.BaseURL != "")
	}
	index, err := strconv.Atoi(choice)
	if err != nil || index < 0 || index > len(discovered) {
		return cfg, fmt.Errorf("invalid model selection %q", choice)
	}
	if index == 0 {
		return promptForModel(reader, cfg, configPath, opts.BaseURL != "")
	}
	selected := discovered[index-1]
	cfg.Model.Provider, cfg.Model.BaseURL, cfg.Model.Model = selected.Provider, selected.BaseURL, selected.ID
	return cfg, nil
}

func promptForModel(reader *bufio.Reader, cfg config.Config, configPath string, baseURLExplicit bool) (config.Config, error) {
	fmt.Println("\nNo model was selected from discovery.")
	fmt.Printf("Provider [lm_studio/ollama/openai/openai_compatible] (%s): ", cfg.Model.Provider)
	providerLine, err := readLine(reader)
	if err != nil {
		return cfg, err
	}
	if providerLine != "" {
		previousProvider := cfg.Model.Provider
		cfg.Model.Provider = normalizeProvider(providerLine)
		if cfg.Model.Provider == "openai" && previousProvider != "openai" && strings.TrimSpace(cfg.Model.APIKey) == "lm-studio" {
			cfg.Model.APIKey = ""
		}
		if cfg.Model.Provider == "openai_compatible" && previousProvider != "openai_compatible" && !baseURLExplicit {
			cfg.Model.BaseURL = ""
		}
	}
	cfg = applyProviderDefault(cfg)
	if cfg.Model.Provider == "openai_compatible" && !baseURLExplicit && strings.TrimSpace(cfg.Model.BaseURL) == "" {
		fmt.Print("OpenAI-compatible base URL: ")
		baseLine, baseErr := readLine(reader)
		if baseErr != nil {
			return cfg, baseErr
		}
		cfg.Model.BaseURL = baseLine
	}
	fmt.Print("Model ID: ")
	modelLine, err := readLine(reader)
	if err != nil {
		return cfg, err
	}
	cfg.Model.Model = modelLine
	if cfg.Model.Model == "" {
		return cfg, fmt.Errorf("no model selected; set model.model in %s or run coder --select-model", configPath)
	}
	return cfg, ensureProviderURL(cfg)
}

func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func normalizeProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "lmstudio", "lm-studio", "lm_studio":
		return "lm_studio"
	case "ollama":
		return "ollama"
	case "openai":
		return "openai"
	case "openai-compatible", "openai_compatible":
		return "openai_compatible"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

func applyProviderDefault(cfg config.Config) config.Config {
	switch cfg.Model.Provider {
	case "lm_studio":
		cfg.Model.BaseURL = "http://localhost:1234/v1"
	case "ollama":
		cfg.Model.BaseURL = "http://localhost:11434/v1"
	case "openai":
		cfg.Model.BaseURL = "https://api.openai.com/v1"
	}
	return cfg
}

func ensureProviderURL(cfg config.Config) error {
	switch cfg.Model.Provider {
	case "lm_studio", "ollama", "openai", "openai_compatible":
		if strings.TrimSpace(cfg.Model.BaseURL) == "" {
			return fmt.Errorf("model.base_url is required for %s", cfg.Model.Provider)
		}
		return nil
	default:
		return fmt.Errorf("unsupported model provider %q", cfg.Model.Provider)
	}
}

// Small path helpers are kept here so the app package remains the composition root.
func isAbsolute(path string) bool { return filepath.IsAbs(path) }
func join(a, b string) string     { return filepath.Join(a, b) }
