package analytics

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDatasetRegistryContainsOnlySupportedAnalytics(t *testing.T) {
	for _, key := range []string{
		"revenue.summary", "revenue.trends", "revenue.channels",
		"orders.summary", "orders.trends", "orders.status",
		"products.performance", "customers.growth", "customers.retention",
		"payments.performance", "conversations.overview", "conversations.channels",
		"fulfillment.performance",
	} {
		if _, ok := datasetRegistry[key]; !ok {
			t.Errorf("expected dataset %q in registry", key)
		}
	}
	for _, unavailable := range []string{"inventory.health", "marketing.campaigns"} {
		if _, ok := datasetRegistry[unavailable]; ok {
			t.Errorf("unsupported dataset %q must not be registered", unavailable)
		}
	}
}

func TestValidateDatasetSelectionRejectsUnsafeOrInvalidRequests(t *testing.T) {
	tests := []struct {
		name      string
		selection []datasetSelection
		max       int
	}{
		{
			name:      "unknown key",
			selection: []datasetSelection{{Key: "orders.raw_sql"}},
			max:       5,
		},
		{
			name: "duplicate key",
			selection: []datasetSelection{
				{Key: "revenue.summary"}, {Key: "revenue.summary"},
			},
			max: 5,
		},
		{
			name: "unsupported dimension",
			selection: []datasetSelection{{
				Key: "revenue.summary", Parameters: datasetParameters{Dimension: "customer_email"},
			}},
			max: 5,
		},
		{
			name: "unsupported filter",
			selection: []datasetSelection{{
				Key: "revenue.summary", Parameters: datasetParameters{Filters: map[string]string{"business_id": "another-business"}},
			}},
			max: 5,
		},
		{
			name: "selection limit",
			selection: []datasetSelection{
				{Key: "revenue.summary"}, {Key: "orders.summary"},
			},
			max: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateDatasetSelection(test.selection, test.max); err == nil {
				t.Fatal("validateDatasetSelection() accepted invalid selection")
			}
		})
	}
}

func TestDatasetSelectionAllowsSupportedFiltersAndPeriods(t *testing.T) {
	selection := []datasetSelection{{
		Key: "revenue.channels",
		Parameters: datasetParameters{
			Period: "90d", Comparison: "previous_period",
			Filters: map[string]string{"channel": "whatsapp"}, MaxResults: 10,
		},
	}}
	if err := validateDatasetSelection(selection, 5); err != nil {
		t.Fatalf("validateDatasetSelection() rejected supported selection: %v", err)
	}
}

func TestDeterministicDatasetSelectionScopesAndLimitsQuestions(t *testing.T) {
	if _, inScope := deterministicDatasetSelection("Tell me a joke", QueryParams{}, 5); inScope {
		t.Fatal("off-topic question was classified as analytics")
	}
	selection, inScope := deterministicDatasetSelection("Why did revenue change this period?", QueryParams{}, 2)
	if !inScope || len(selection) != 2 {
		t.Fatalf("selection = %#v, inScope = %v; want two scoped datasets", selection, inScope)
	}
	if selection[0].Key != "revenue.summary" || selection[1].Key != "revenue.trends" {
		t.Fatalf("selected keys = %q, %q", selection[0].Key, selection[1].Key)
	}

	channelSelection, inScope := deterministicDatasetSelection("Which channel converts best?", QueryParams{}, 5)
	if !inScope || len(channelSelection) != 2 {
		t.Fatalf("channel selection = %#v, inScope = %v; want both channel datasets", channelSelection, inScope)
	}
	if channelSelection[0].Key != "revenue.channels" || channelSelection[1].Key != "conversations.channels" {
		t.Fatalf("selected channel keys = %q, %q", channelSelection[0].Key, channelSelection[1].Key)
	}

	if _, inScope := deterministicDatasetSelection("How is my store doing?", QueryParams{}, 5); !inScope {
		t.Fatal("business-performance question was classified as off-topic")
	}
}

func TestDatasetCatalogueIsVersionedAndLimited(t *testing.T) {
	raw, err := datasetCatalogueJSON(3)
	if err != nil {
		t.Fatalf("datasetCatalogueJSON() error = %v", err)
	}
	var catalogue struct {
		Version       string                  `json:"version"`
		MaxSelections int                     `json:"max_selections"`
		Datasets      []datasetCatalogueEntry `json:"datasets"`
	}
	if err := json.Unmarshal(raw, &catalogue); err != nil {
		t.Fatalf("unmarshal catalogue: %v", err)
	}
	if catalogue.Version != datasetCatalogueVersion || catalogue.MaxSelections != 3 {
		t.Fatalf("catalogue version/limit = %q/%d", catalogue.Version, catalogue.MaxSelections)
	}
	if len(catalogue.Datasets) != len(datasetRegistry) {
		t.Fatalf("catalogue has %d datasets, want %d", len(catalogue.Datasets), len(datasetRegistry))
	}
}

func TestDatasetEmptyMeasurementsAreRecognized(t *testing.T) {
	if datasetHasNonzeroMeasurement(json.RawMessage(`{"meta":{"days":30},"total_orders":{"current":0},"time_series":[{"orders_count":0}]}`)) {
		t.Fatal("empty dataset was treated as having non-zero measurements")
	}
	if !datasetHasNonzeroMeasurement(json.RawMessage(`{"meta":{"days":30},"total_orders":{"current":2}}`)) {
		t.Fatal("dataset with measured values was treated as empty")
	}
}

func TestMetricDefinitionsAreLimitedToRetrievedDomains(t *testing.T) {
	definitions := metricDefinitionsForDatasets([]AIDataset{
		{Domain: "revenue"},
		{Domain: "customers"},
	})
	if len(definitions) == 0 {
		t.Fatal("expected canonical metric definitions for selected domains")
	}
	for _, definition := range definitions {
		if definition.Key == "delivery_success_rate" {
			t.Fatal("unselected fulfillment metric was included in the analysis context")
		}
	}
}

func TestVisualValidationResolvesOnlyRetrievedDatasetReferences(t *testing.T) {
	datasets := []AIDataset{{
		Ref: "dataset_revenue_trends", Key: "revenue.trends", Currency: "NGN",
		Data: json.RawMessage(`{"time_series":[]}`),
	}}
	limitations := []string{}
	visuals, limitations := validateAndResolveVisuals([]AIVisual{
		{
			Kind: "chart", Title: "Revenue trend", DatasetRef: "dataset_revenue_trends",
			DataKey: "time_series", ChartType: "line", XKey: "label",
			Series: []AIVisualSeries{{Key: "paid_revenue_minor", Label: "Paid revenue"}},
		},
		{
			Kind: "chart", Title: "Forged dataset", DatasetRef: "dataset_unselected",
			DataKey: "time_series", ChartType: "line", XKey: "label",
			Series: []AIVisualSeries{{Key: "paid_revenue_minor", Label: "Revenue"}},
		},
	}, datasets, limitations)
	if len(visuals) != 1 || visuals[0].DatasetRef != datasets[0].Ref {
		t.Fatalf("validated visuals = %#v, want only the retrieved dataset reference", visuals)
	}
	if len(limitations) == 0 || !strings.Contains(limitations[0], "not retrieved") {
		t.Fatalf("limitations = %#v, want invalid dataset reference noted", limitations)
	}
}

func TestAnalysisRejectsUnsupportedNumericClaims(t *testing.T) {
	datasets := []AIDataset{{
		Data: json.RawMessage(`{"orders_count":12,"rate_percent":25.5,"change_percent":-3}`),
	}}
	result := AIAnalysisResult{Summary: "Orders reached 12."}
	if !analysisNumbersAreGrounded(result, "How many orders?", datasets) {
		t.Fatal("supported numeric value was rejected")
	}
	result.Summary = "Revenue changed by -3%."
	if !analysisNumbersAreGrounded(result, "How many orders?", datasets) {
		t.Fatal("supported negative numeric value was rejected")
	}
	result.Summary = "Orders reached 99."
	if analysisNumbersAreGrounded(result, "How many orders?", datasets) {
		t.Fatal("unsupported numeric value was accepted")
	}
}

func TestSetAIAnalystMaxDatasetsValidatesConfigurableLimit(t *testing.T) {
	service := &Service{}
	if err := service.SetAIAnalystMaxDatasets(7); err != nil {
		t.Fatalf("SetAIAnalystMaxDatasets() error = %v", err)
	}
	if got := service.maxDatasetLimit(); got != 7 {
		t.Fatalf("maxDatasetLimit() = %d, want 7", got)
	}
	if err := service.SetAIAnalystMaxDatasets(hardMaxDatasets + 1); err == nil {
		t.Fatal("SetAIAnalystMaxDatasets() accepted a value above the hard limit")
	}
}
