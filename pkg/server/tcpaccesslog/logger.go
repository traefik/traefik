package tcpaccesslog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/sirupsen/logrus"
	otypes "github.com/traefik/traefik/v3/pkg/observability/types"
	"go.opentelemetry.io/contrib/bridges/otellogrus"
	otelsdk "go.opentelemetry.io/otel/sdk/log"
)

// Logger writes the TCP access logs, in the JSON format, and exports them with OTLP when configured.
// It is shared by the access log middlewares of all the TCP routers.
type Logger struct {
	config    *otypes.TCPAccessLog
	formatter logrus.Formatter

	// writeFile is false when only OTLP is used.
	writeFile bool

	// otlpLogger exports the log lines with OTLP, with the formatted log line as body.
	// It is nil when OTLP is not used.
	otlpLogger *logrus.Logger
	// otlpProvider is shut down on close, so that the log lines it batched are exported.
	otlpProvider *otelsdk.LoggerProvider

	// muClosed protects closed, which is set on close.
	// The connections still open when the entry points are stopped end after the logger is closed,
	// and their log lines are dropped.
	muClosed sync.RWMutex
	closed   bool

	// muFile protects the file, which is replaced on rotation.
	muFile sync.Mutex
	file   io.WriteCloser

	// The log lines are only buffered when the buffering size is greater than zero.
	logChan chan logLine
	wg      sync.WaitGroup
}

type logLine struct {
	fields logrus.Fields
	time   time.Time
}

// NewLogger creates a new TCP access Logger.
func NewLogger(ctx context.Context, config *otypes.TCPAccessLog) (*Logger, error) {
	var file io.WriteCloser = noopCloser{os.Stdout}
	if len(config.FilePath) > 0 {
		f, err := openFile(config.FilePath)
		if err != nil {
			return nil, err
		}
		file = f
	}

	logger := &Logger{
		config:    config,
		formatter: &logrus.JSONFormatter{TimestampFormat: time.RFC3339Nano},
		writeFile: config.OTLP == nil || config.DualOutput,
		file:      file,
	}

	if config.OTLP != nil {
		otelLoggerProvider, err := config.OTLP.NewLoggerProvider(ctx)
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("setting up OpenTelemetry logger provider: %w", err)
		}

		// The OTLP logger only exports the log lines through its hook,
		// so it does not format them for its output.
		logger.otlpLogger = &logrus.Logger{
			Out:       io.Discard,
			Formatter: noopFormatter{},
			Hooks:     make(logrus.LevelHooks),
			Level:     logrus.InfoLevel,
		}
		logger.otlpLogger.Hooks.Add(otellogrus.NewHook("traefik", otellogrus.WithLoggerProvider(otelLoggerProvider)))
		logger.otlpProvider = otelLoggerProvider
	}

	if config.BufferingSize > 0 {
		logger.logChan = make(chan logLine, config.BufferingSize)
		logger.wg.Go(func() {
			for line := range logger.logChan {
				logger.write(line)
			}
		})
	}

	return logger, nil
}

// Close writes the buffered log lines, exports the ones batched for OTLP, and closes the log file.
// The log lines logged afterward are dropped.
func (l *Logger) Close() error {
	l.muClosed.Lock()
	if l.closed {
		l.muClosed.Unlock()
		return nil
	}

	l.closed = true
	if l.logChan != nil {
		close(l.logChan)
	}
	l.muClosed.Unlock()

	l.wg.Wait()

	var errs []error
	if l.otlpProvider != nil {
		// As for the tracing provider, the export of the batched log lines is bounded on shutdown.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := l.otlpProvider.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("shutting down OpenTelemetry logger provider: %w", err))
		}
	}

	l.muFile.Lock()
	defer l.muFile.Unlock()

	if err := l.file.Close(); err != nil {
		errs = append(errs, fmt.Errorf("closing TCP access log file: %w", err))
	}

	return errors.Join(errs...)
}

// Rotate closes and reopens the log file to allow for rotation by an external source.
// It does nothing once the logger is closed, as the reopened file would never be closed.
func (l *Logger) Rotate() error {
	if l.config.FilePath == "" {
		return nil
	}

	l.muClosed.RLock()
	defer l.muClosed.RUnlock()

	if l.closed {
		return nil
	}

	l.muFile.Lock()
	defer l.muFile.Unlock()

	file, err := openFile(l.config.FilePath)
	if err != nil {
		return err
	}

	_ = l.file.Close()
	l.file = file

	return nil
}

func (l *Logger) log(fields logrus.Fields) {
	// The line is timestamped when the connection ends, even when it is written later on.
	line := logLine{fields: fields, time: time.Now()}

	// The read lock is held while the line is sent, so that the channel is not closed meanwhile.
	l.muClosed.RLock()
	defer l.muClosed.RUnlock()

	if l.closed {
		return
	}

	if l.logChan != nil {
		l.logChan <- line
		return
	}

	l.write(line)
}

// write formats the given log line once, for the file and as the OTLP body.
func (l *Logger) write(line logLine) {
	formatted, err := l.formatter.Format(&logrus.Entry{
		Data:  line.fields,
		Time:  line.time,
		Level: logrus.InfoLevel,
	})
	if err != nil {
		log.Error().Err(err).Msg("Unable to format the TCP access log line")
	}

	if l.writeFile && err == nil {
		l.writeToFile(formatted)
	}

	if l.otlpLogger == nil {
		return
	}

	// As for the HTTP access logs, the body is the formatted log line,
	// as some observability platforms parse it instead of the attributes.
	// When the formatting fails, the log line is still exported with its attributes,
	// and the empty JSON object keeps the body parseable as the other ones.
	body := "{}"
	if err == nil {
		body = string(formatted)
	}

	l.otlpLogger.WithFields(line.fields).WithTime(line.time).Println(body)
}

func (l *Logger) writeToFile(formatted []byte) {
	l.muFile.Lock()
	defer l.muFile.Unlock()

	if _, err := l.file.Write(formatted); err != nil {
		log.Error().Err(err).Msg("Unable to write the TCP access log line")
	}
}

func openFile(filePath string) (*os.File, error) {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating TCP access log path %s: %w", dir, err)
	}

	file, err := os.OpenFile(filePath, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o664)
	if err != nil {
		return nil, fmt.Errorf("opening TCP access log file %s: %w", filePath, err)
	}

	return file, nil
}

// noopCloser keeps the standard output open when the logger is closed.
type noopCloser struct {
	*os.File
}

func (n noopCloser) Close() error {
	return nil
}

// noopFormatter does not format the log lines,
// for the loggers which only export them through their hooks.
type noopFormatter struct{}

func (noopFormatter) Format(*logrus.Entry) ([]byte, error) {
	return nil, nil
}
