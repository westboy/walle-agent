package storage

import (
	"errors"
	"testing"
	"time"
)

func TestProviderAuthMetadataAndSubscriptionBilling(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewProviderRepo(db)
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	provider := &Provider{ID: "codex", Type: "openai-codex", Name: "ChatGPT", BaseURL: "https://chatgpt.com/backend-api/codex",
		ModelsJSON: "[]", Enabled: true, AuthKind: "openai-codex-oauth", AccountID: "account-1", AccountLabel: "dev@example.com",
		AuthStatus: "ready", AuthRevision: "auth-1", CredentialExpiresAt: &expires, AuthMetadataJSON: `{"planType":"plus"}`}
	if err := repo.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.Get(ctx, provider.ID)
	if err != nil || stored.AccountID != "account-1" || stored.CredentialExpiresAt == nil || !stored.CredentialExpiresAt.Equal(expires) {
		t.Fatalf("stored provider = %+v, %v", stored, err)
	}
	if err := repo.UpdateAuth(ctx, provider.ID, ProviderAuthUpdate{ExpectedAuthRevision: "stale", AuthRevision: "auth-2"}); !errors.Is(err, ErrProviderAuthRevision) {
		t.Fatalf("stale auth update = %v", err)
	}

	conversation := usageFixtureConversation(t, db, Conversation{Title: "订阅计量"})
	run := usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID})
	prices, usage := NewPriceRepo(db), NewUsageRepo(db)
	if err := prices.Set(ctx, &ModelPrice{ProviderID: provider.ID, Model: "gpt-test", Currency: "USD", InputPerMillion: 10, OutputPerMillion: 20}); err != nil {
		t.Fatal(err)
	}
	attempt, err := usage.BeginAttempt(ctx, BeginUsageAttemptInput{ID: "subscription-1", LogicalRequestID: "logical-1", RunID: run.ID,
		ProviderID: provider.ID, Model: "gpt-test", Purpose: UsagePurposeWork, BillingKind: UsageBillingSubscription})
	if err != nil {
		t.Fatal(err)
	}
	if attempt.BillingKind != UsageBillingSubscription || attempt.Price != nil || attempt.Currency != "" {
		t.Fatalf("subscription attempt inherited API price: %+v", attempt)
	}
}
