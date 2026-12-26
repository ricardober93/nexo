// Command nexo exposes operational commands for audited replay and DLQ
// redrive.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	identitypostgres "github.com/ricardober93/nexo/internal/identity/adapters/postgres"
	"github.com/ricardober93/nexo/internal/platform/config"
	"github.com/ricardober93/nexo/internal/platform/inbox"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nexo <replay|dlq>")
	}
	switch args[0] {
	case "replay":
		return runReplay(args[1:])
	case "dlq":
		if len(args) < 2 || args[1] != "redrive" {
			return errors.New("usage: nexo dlq redrive --message <id> --actor <actor> --reason <reason>")
		}
		return runDLQRedrive(args[2:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	consumer := fs.String("consumer", "", "consumer name")
	source := fs.String("source", "outbox", "outbox or kafka")
	fromID := fs.String("from", "", "first outbox id")
	toID := fs.String("to", "", "last outbox id")
	topic := fs.String("topic", "", "kafka topic for kafka replay")
	fromOffset := fs.Int64("from-offset", 0, "first kafka offset")
	toOffset := fs.Int64("to-offset", -1, "last kafka offset")
	actor := fs.String("actor", "", "operator actor")
	reason := fs.String("reason", "", "audit reason")
	brokersRaw := fs.String("brokers", os.Getenv("NEXO_KAFKA_BROKERS"), "comma-separated kafka brokers")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	pool, operator, err := buildOperator(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	var report inbox.ReplayReport
	switch strings.ToLower(strings.TrimSpace(*source)) {
	case "outbox":
		if *fromID == "" || *toID == "" {
			return errors.New("replay: --from and --to are required for outbox replay")
		}
		report, err = operator.ReplayOutbox(ctx, *consumer, *fromID, *toID, *actor, *reason)
	case "kafka":
		brokers := splitCSV(*brokersRaw)
		report, err = operator.ReplayKafka(ctx, brokers, *consumer, *topic, *fromOffset, *toOffset, *actor, *reason)
	default:
		return fmt.Errorf("replay: unsupported source %q", *source)
	}
	if err != nil {
		return err
	}
	fmt.Printf("replayed=%d tenants=%d\n", report.Scanned, len(report.Tenants))
	return nil
}

func runDLQRedrive(args []string) error {
	fs := flag.NewFlagSet("dlq redrive", flag.ContinueOnError)
	messageID := fs.String("message", "", "dlq message id")
	actor := fs.String("actor", "", "operator actor")
	reason := fs.String("reason", "", "audit reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	pool, operator, err := buildOperator(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := operator.RedriveDLQ(ctx, *messageID, *actor, *reason); err != nil {
		return err
	}
	fmt.Printf("redriven=%s\n", *messageID)
	return nil
}

func buildOperator(ctx context.Context) (*pgxpool.Pool, *inbox.Operator, error) {
	cfg, err := config.FromEnv()
	if err != nil {
		return nil, nil, err
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, nil, fmt.Errorf("connect db: %w", err)
	}
	operator, err := inbox.NewOperator(pool, inbox.NewIdentityAuditRecorder(identitypostgres.NewAuditRecorder(pool)), 3, 100*time.Millisecond)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	if err := operator.RegisterConsumer("payment-projection", inbox.NewPaymentProjectionHandler(pool)); err != nil {
		pool.Close()
		return nil, nil, err
	}
	if err := operator.RegisterConsumer("webhook-dispatcher", inbox.NewWebhookDispatcherHandler(pool)); err != nil {
		pool.Close()
		return nil, nil, err
	}
	return pool, operator, nil
}

func splitCSV(raw string) []string {
	out := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
