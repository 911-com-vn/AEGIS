package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/pgsource"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wireIntegration builds F19 webhook ingress, automations, reply and merge.
func wireIntegration(pool *pgxpool.Pool, defStore *definition.PostgresStore, workItemSvc *workitem.Service,
	ledger audit.Ledger) (*router.WebhookDeps, *router.FactoryIntegrationDeps, automation.CronStore) {
	// ---- F19: Webhook ingress + automations + reply/merge ----
	autoSource := pgsource.NewPostgresAutomationSource(pool)
	deliveryStore := integration.NewPostgresDeliveryStore(pool)
	secrets := integration.NewSecretResolver(os.Getenv("AEGIS_INTEGRATION_SECRETS_FILE"), "")
	admission := integration.NewAdmissionFromEnv()
	registry := integration.NewRegistry(&integration.OutboundHTTP{
		Timeout: 10 * time.Second, BaseURL: loopbackAPIBase(os.Getenv("AEGIS_INTEGRATION_API_BASE_URL")),
	}, nil)
	mergeLookup := &pgMergeLookup{pool: pool}
	processor := &integration.Processor{
		Store:       deliveryStore,
		Registry:    registry,
		Automations: autoSource,
		Creator:     workItemSvc,
		Merge: &integration.MergeHandler{
			Artifacts:        mergeLookup,
			WorkItems:        mergeLookup,
			Notifier:         workItemSvc,
			PostMergeWatcher: newDecisionLog(pool).onWebhookMerge(newPostMergeWatcherHook(pool)),
		},
		Admission: admission,
	}
	go newReplyRelay(pool, registry, deliveryStore, admission).run(context.Background())
	webhookDeps := &router.WebhookDeps{
		Store: deliveryStore, Registry: registry, Secrets: secrets,
		Bindings:  integration.NewPostgresWebhookBindingStore(pool),
		Enqueuer:  &f19DeliveryEnqueuer{processor: processor},
		Admission: admission, Ledger: ledger,
	}
	integrationDeps := &router.FactoryIntegrationDeps{
		FactoryStore: defStore, Automations: autoSource, Deliveries: deliveryStore,
		Registry: registry, Secrets: secrets, Creator: workItemSvc,
		Admission: admission, Ledger: ledger,
		PublicBaseURL: os.Getenv("AEGIS_PUBLIC_BASE_URL"),
	}

	return webhookDeps, integrationDeps, autoSource
}

// f19DeliveryEnqueuer processes accepted webhook deliveries asynchronously
// after the 202 ACK, with delivery idempotency enforced by the store.
type f19DeliveryEnqueuer struct{ processor *integration.Processor }

func (e *f19DeliveryEnqueuer) EnqueueIntegration(ctx context.Context, deliveryRowID, source string) error {
	if e == nil || e.processor == nil {
		return fmt.Errorf("integration processor unavailable")
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := e.processor.Process(bg, deliveryRowID); err != nil {
			log.Printf("gatewayd: F19 delivery %s (%s): %v", deliveryRowID, source, err)
		}
	}()
	return nil
}

// f20CronCreate materializes a cron occurrence into one F16 work item
// (source=cron) through the single queue.Enqueue dispatch path.
func f20CronCreate(svc *workitem.Service) automation.CronCreateFunc {
	return func(ctx context.Context, a automation.FactoryAutomation, occurrence string, scheduledAt time.Time) error {
		title := a.DisplayName
		if title == "" {
			title = a.Name
		}
		if title == "" {
			title = "Scheduled automation " + a.ID
		}
		_, _, err := svc.Create(ctx, workitem.CreateInput{
			FactoryID:            a.FactoryID,
			WorkspaceID:          a.WorkspaceID,
			DefinitionSnapshotID: a.DefinitionSnapshotID,
			Source:               "cron",
			SourceRef:            map[string]any{"provider": "cron", "automation_id": a.ID, "automation_name": a.Name, "occurrence": occurrence},
			IdempotencyKey:       "cron:" + occurrence,
			Title:                title,
			Body:                 a.Prompt,
			StartStage:           a.TargetStage,
			CreatedBy:            "usr_automation",
			ActorType:            "system",
		})
		return err
	}
}
