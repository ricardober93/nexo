package providers_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ricardober93/nexo/internal/providers"
)

func validProviderConfig(id string) providers.ProviderConfig {
	return providers.ProviderConfig{
		ID:        id,
		BaseURL:   "http://127.0.0.1:8081",
		TimeoutMS: 1000,
		Capabilities: providers.Capabilities{
			Currencies:     []string{"EUR", "USD"},
			Operations:     []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel, providers.OperationRefund},
			MinAmountMinor: 1,
			MaxAmountMinor: 1_000_000,
		},
	}
}

func TestRegistryRegistersAndListsProviders(t *testing.T) {
	alpha := validProviderConfig("alpha-pay")
	beta := validProviderConfig("beta-pay")
	beta.Capabilities.Operations = []string{providers.OperationAuthorize, providers.OperationCapture, providers.OperationCancel}

	registry, err := providers.NewRegistry([]providers.ProviderConfig{alpha, beta})
	if err != nil {
		t.Fatalf("NewRegistry() unexpected error = %v", err)
	}
	gateway, err := registry.Gateway("alpha-pay")
	if err != nil || gateway == nil {
		t.Fatalf("Gateway(alpha-pay) = %v, %v", gateway, err)
	}
	if _, err := registry.Gateway("missing"); !errors.Is(err, providers.ErrUnknownProvider) {
		t.Fatalf("Gateway(missing) error = %v, want %v", err, providers.ErrUnknownProvider)
	}

	caps, err := registry.Capabilities(context.Background(), "beta-pay")
	if err != nil {
		t.Fatalf("Capabilities(beta-pay) unexpected error = %v", err)
	}
	if caps.ProviderID != "beta-pay" {
		t.Fatalf("capabilities provider_id = %q", caps.ProviderID)
	}
	for _, operation := range caps.Operations {
		if operation == providers.OperationRefund {
			t.Fatalf("beta-pay capabilities = %v, must not include REFUND", caps.Operations)
		}
	}
	list, err := registry.List(context.Background())
	if err != nil || len(list) != 2 || list[0].ProviderID != "alpha-pay" || list[1].ProviderID != "beta-pay" {
		t.Fatalf("List() = %+v, %v", list, err)
	}
}

func TestRegistryRejectsDuplicateProvidersAndMissingCapabilities(t *testing.T) {
	alpha := validProviderConfig("alpha-pay")
	if _, err := providers.NewRegistry([]providers.ProviderConfig{alpha, alpha}); err == nil {
		t.Fatal("NewRegistry() duplicate providers error = nil, want error")
	}

	noCancel := validProviderConfig("alpha-pay")
	noCancel.Capabilities.Operations = []string{providers.OperationAuthorize, providers.OperationCapture}
	if _, err := providers.NewRegistry([]providers.ProviderConfig{noCancel}); err == nil {
		t.Fatal("NewRegistry() missing mandatory operation error = nil, want error")
	}

	noCurrencies := validProviderConfig("alpha-pay")
	noCurrencies.Capabilities.Currencies = nil
	if _, err := providers.NewRegistry([]providers.ProviderConfig{noCurrencies}); err == nil {
		t.Fatal("NewRegistry() missing currencies error = nil, want error")
	}

	badURL := validProviderConfig("alpha-pay")
	badURL.BaseURL = "ftp://example.com"
	if _, err := providers.NewRegistry([]providers.ProviderConfig{badURL}); err == nil {
		t.Fatal("NewRegistry() invalid base_url error = nil, want error")
	}

	mismatchedCapabilities := validProviderConfig("alpha-pay")
	mismatchedCapabilities.Capabilities.ProviderID = "other"
	if _, err := providers.NewRegistry([]providers.ProviderConfig{mismatchedCapabilities}); err == nil {
		t.Fatal("NewRegistry() mismatched capabilities provider error = nil, want error")
	}
}

func TestParseProviderConfigs(t *testing.T) {
	raw := `[{"id":"alpha-pay","base_url":"http://127.0.0.1:8081","timeout_ms":500,"capabilities":{"currencies":["EUR"],"operations":["AUTHORIZE","CAPTURE","CANCEL"],"min_amount_minor":1,"max_amount_minor":1000}}]`
	configs, err := providers.ParseProviderConfigs(raw)
	if err != nil || len(configs) != 1 || configs[0].ID != "alpha-pay" {
		t.Fatalf("ParseProviderConfigs() = %+v, %v", configs, err)
	}
	if configs, err := providers.ParseProviderConfigs("   "); err != nil || configs != nil {
		t.Fatalf("ParseProviderConfigs(empty) = %+v, %v", configs, err)
	}
	if _, err := providers.ParseProviderConfigs(`[{"id":"alpha-pay","unknown":true}]`); err == nil {
		t.Fatal("ParseProviderConfigs() unknown field error = nil, want error")
	}
}
