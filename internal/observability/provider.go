package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	instrumentationName = "github.com/ubpat16/coder/internal/observability"
	metricInterval      = 15 * time.Second
)

var noopTracer = noop.NewTracerProvider().Tracer(instrumentationName)

// Provider owns the OpenTelemetry SDK lifecycle. A disabled Provider is a
// cheap no-op and keeps the application independent from telemetry settings.
type Provider struct {
	enabled bool

	tracerProvider *sdktrace.TracerProvider
	meterProvider  *sdkmetric.MeterProvider
	loggerProvider *sdklog.LoggerProvider

	requests *RequestTracker

	agentRuns         metric.Int64Counter
	agentRunDuration  metric.Float64Histogram
	sessionRecoveries metric.Int64Counter
	recoveryDuration  metric.Float64Histogram
	snapshotReads     metric.Int64Counter
	snapshotDuration  metric.Float64Histogram

	shutdownOnce sync.Once
	shutdownErr  error
}

// New configures OTLP exporters from standard OpenTelemetry environment
// variables or a project-local Logfire CLI credentials file. Telemetry remains
// opt-in: without an endpoint or usable Logfire credentials, no exporter is
// created. Exporter setup is local and does not contact the backend until data
// is exported.
func New(ctx context.Context, serviceVersion string) (*Provider, error) {
	cfg := loadConfig(serviceVersion, os.Getenv)
	if !cfg.Enabled {
		return &Provider{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	attributes := []attribute.KeyValue{attribute.String("service.name", cfg.ServiceName)}
	if cfg.ServiceVersion != "" {
		attributes = append(attributes, attribute.String("service.version", cfg.ServiceVersion))
	}
	// Use a schemaless resource rather than the SDK's default detectors. This
	// keeps host, process-command-line, and environment-derived attributes out
	// of exported telemetry by construction.
	res := resource.NewSchemaless(attributes...)

	provider := &Provider{enabled: true}
	cleanup := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = provider.Shutdown(shutdownCtx)
	}

	// Exporters honor standard OTEL_EXPORTER_OTLP_* environment settings.
	// Project-discovered Logfire endpoints and credentials are passed through
	// explicit exporter options, so secrets never enter child process env.
	// Signal-specific endpoints are supported independently.
	baseEndpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	traceEndpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	metricEndpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"))
	logsEndpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"))

	if baseEndpoint != "" || traceEndpoint != "" || cfg.traceEndpoint != "" {
		var exporterOptions []otlptracehttp.Option
		if cfg.traceEndpoint != "" {
			exporterOptions = append(exporterOptions, otlptracehttp.WithEndpointURL(cfg.traceEndpoint))
		}
		if len(cfg.traceHeaders) > 0 {
			exporterOptions = append(exporterOptions, otlptracehttp.WithHeaders(cfg.traceHeaders))
		}
		exporter, exportErr := otlptracehttp.New(ctx, exporterOptions...)
		if exportErr != nil {
			cleanup()
			return nil, fmt.Errorf("create OTLP trace exporter: %w", exportErr)
		}
		provider.tracerProvider = sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(exporter),
			sdktrace.WithResource(res),
		)
	}

	if baseEndpoint != "" || metricEndpoint != "" || cfg.metricEndpoint != "" {
		var exporterOptions []otlpmetrichttp.Option
		if cfg.metricEndpoint != "" {
			exporterOptions = append(exporterOptions, otlpmetrichttp.WithEndpointURL(cfg.metricEndpoint))
		}
		if len(cfg.metricHeaders) > 0 {
			exporterOptions = append(exporterOptions, otlpmetrichttp.WithHeaders(cfg.metricHeaders))
		}
		exporter, exportErr := otlpmetrichttp.New(ctx, exporterOptions...)
		if exportErr != nil {
			cleanup()
			return nil, fmt.Errorf("create OTLP metrics exporter: %w", exportErr)
		}
		provider.meterProvider = sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithInterval(metricInterval))),
			sdkmetric.WithResource(res),
		)
		if err := provider.initializeMetrics(); err != nil {
			cleanup()
			return nil, fmt.Errorf("initialize OpenTelemetry metrics: %w", err)
		}
	}

	if baseEndpoint != "" || logsEndpoint != "" || cfg.logsEndpoint != "" {
		var exporterOptions []otlploghttp.Option
		if cfg.logsEndpoint != "" {
			exporterOptions = append(exporterOptions, otlploghttp.WithEndpointURL(cfg.logsEndpoint))
		}
		if len(cfg.logsHeaders) > 0 {
			exporterOptions = append(exporterOptions, otlploghttp.WithHeaders(cfg.logsHeaders))
		}
		exporter, exportErr := otlploghttp.New(ctx, exporterOptions...)
		if exportErr != nil {
			cleanup()
			return nil, fmt.Errorf("create OTLP logs exporter: %w", exportErr)
		}
		provider.loggerProvider = sdklog.NewLoggerProvider(
			sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
			sdklog.WithResource(res),
		)
	}

	// Install globals only after every configured exporter and instrument has
	// been constructed successfully. A partial setup failure must not leave
	// application code holding a shut-down global provider.
	if provider.tracerProvider != nil {
		otel.SetTracerProvider(provider.tracerProvider)
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		))
	}
	if provider.meterProvider != nil {
		otel.SetMeterProvider(provider.meterProvider)
	}
	if provider.loggerProvider != nil {
		otel.SetLoggerProvider(provider.loggerProvider)
	}
	// Exporter errors are asynchronous. Keep the local diagnostic useful while
	// avoiding accidental disclosure of response bodies, URLs, or credentials.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		slog.Warn("OpenTelemetry export failed", "error_type", fmt.Sprintf("%T", err))
	}))

	return provider, nil
}

func (p *Provider) initializeMetrics() error {
	if p == nil || p.meterProvider == nil {
		return nil
	}
	meter := p.meterProvider.Meter(instrumentationName)
	var err error
	if p.agentRuns, err = meter.Int64Counter("coder.agent.runs", metric.WithDescription("Number of completed or failed Coder agent runs.")); err != nil {
		return err
	}
	if p.agentRunDuration, err = meter.Float64Histogram("coder.agent.run.duration", metric.WithUnit("s"), metric.WithDescription("End-to-end duration of a Coder agent run.")); err != nil {
		return err
	}
	if p.sessionRecoveries, err = meter.Int64Counter("coder.session.recoveries", metric.WithDescription("Number of Coder session recovery attempts.")); err != nil {
		return err
	}
	if p.recoveryDuration, err = meter.Float64Histogram("coder.session.recovery.duration", metric.WithUnit("s"), metric.WithDescription("Time spent reopening and reconciling a durable Agentic session.")); err != nil {
		return err
	}
	if p.snapshotReads, err = meter.Int64Counter("coder.session.snapshots", metric.WithDescription("Number of durable Agentic session snapshots read by Coder.")); err != nil {
		return err
	}
	if p.snapshotDuration, err = meter.Float64Histogram("coder.session.snapshot.duration", metric.WithUnit("s"), metric.WithDescription("Duration of durable Agentic session snapshot reads.")); err != nil {
		return err
	}

	p.requests = NewRequestTracker()
	activeRequests, err := meter.Int64ObservableGauge("coder.agent.model_requests.active", metric.WithDescription("Number of model requests currently in flight."))
	if err != nil {
		return err
	}
	oldestRequestAge, err := meter.Float64ObservableGauge("coder.agent.model_request.oldest_age", metric.WithUnit("s"), metric.WithDescription("Age of the oldest in-flight model request. This remains visible during long model generations."))
	if err != nil {
		return err
	}
	goroutines, err := meter.Int64ObservableGauge("coder.process.goroutines", metric.WithDescription("Number of goroutines currently alive."))
	if err != nil {
		return err
	}
	heapAlloc, err := meter.Int64ObservableGauge("coder.process.memory.heap_alloc", metric.WithUnit("By"), metric.WithDescription("Bytes of allocated heap objects."))
	if err != nil {
		return err
	}
	heapSys, err := meter.Int64ObservableGauge("coder.process.memory.heap_sys", metric.WithUnit("By"), metric.WithDescription("Bytes of heap memory obtained from the operating system."))
	if err != nil {
		return err
	}
	gcCycles, err := meter.Int64ObservableCounter("coder.process.gc.cycles", metric.WithDescription("Total number of completed garbage collection cycles."))
	if err != nil {
		return err
	}
	uptime, err := meter.Float64ObservableGauge("coder.process.uptime", metric.WithUnit("s"), metric.WithDescription("Process uptime in seconds."))
	if err != nil {
		return err
	}
	startedAt := time.Now()
	_, err = meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		active, oldest := p.requests.Snapshot(time.Now())
		observer.ObserveInt64(activeRequests, active)
		observer.ObserveFloat64(oldestRequestAge, oldest.Seconds())
		observer.ObserveInt64(goroutines, int64(runtime.NumGoroutine()))
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		observer.ObserveInt64(heapAlloc, int64(memory.HeapAlloc))
		observer.ObserveInt64(heapSys, int64(memory.HeapSys))
		observer.ObserveInt64(gcCycles, int64(memory.NumGC))
		observer.ObserveFloat64(uptime, time.Since(startedAt).Seconds())
		return nil
	}, activeRequests, oldestRequestAge, goroutines, heapAlloc, heapSys, gcCycles, uptime)
	return err
}

// Enabled reports whether any OTLP signal exporter was configured.
func (p *Provider) Enabled() bool { return p != nil && p.enabled }

// Disabled returns a no-op provider used when telemetry is not configured or
// when optional exporter setup fails. The application remains fully usable.
func Disabled() *Provider { return &Provider{} }

// StartSpan starts an application-owned span. It intentionally accepts only
// caller-authored metadata; callers must not attach prompts, code, file paths,
// tool payloads, or other workspace content.
func (p *Provider) StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	if p == nil || !p.enabled || p.tracerProvider == nil {
		_, span := noopTracer.Start(ctx, name, trace.WithAttributes(attrs...))
		return ctx, span
	}
	return p.tracerProvider.Tracer(instrumentationName).Start(ctx, name, trace.WithAttributes(attrs...))
}

// RecordAgentRun records low-cardinality outcome and duration data only.
func (p *Provider) RecordAgentRun(ctx context.Context, outcome string, duration time.Duration) {
	if p == nil || p.agentRuns == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String("outcome", outcome))
	p.agentRuns.Add(ctx, 1, attrs)
	p.agentRunDuration.Record(ctx, duration.Seconds(), attrs)
}

// RecordRecovery records the outcome and duration of durable session recovery.
func (p *Provider) RecordRecovery(ctx context.Context, outcome, state string, duration time.Duration) {
	if p == nil || p.sessionRecoveries == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("outcome", outcome),
		attribute.String("session.state", state),
	)
	p.sessionRecoveries.Add(ctx, 1, attrs)
	p.recoveryDuration.Record(ctx, duration.Seconds(), attrs)
}

// RecordSnapshot records a durable snapshot read without exposing its contents.
func (p *Provider) RecordSnapshot(ctx context.Context, outcome string, duration time.Duration) {
	if p == nil || p.snapshotReads == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String("outcome", outcome))
	p.snapshotReads.Add(ctx, 1, attrs)
	p.snapshotDuration.Record(ctx, duration.Seconds(), attrs)
}

// Shutdown flushes telemetry exporters before the terminal UI's file logger is
// closed. It is safe to call more than once.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.shutdownOnce.Do(func() {
		var shutdownErrors []error
		if p.loggerProvider != nil {
			if err := p.loggerProvider.Shutdown(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("shutdown OpenTelemetry logs: %w", err))
			}
		}
		if p.meterProvider != nil {
			if err := p.meterProvider.Shutdown(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("shutdown OpenTelemetry metrics: %w", err))
			}
		}
		if p.tracerProvider != nil {
			if err := p.tracerProvider.Shutdown(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("shutdown OpenTelemetry traces: %w", err))
			}
		}
		p.shutdownErr = errors.Join(shutdownErrors...)
	})
	return p.shutdownErr
}
