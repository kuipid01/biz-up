package analytics

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPresentationSchemaIsCompactAndDatasetIndependent(t *testing.T) {
	first, err := json.Marshal(presentationSchemaForDatasets(nil))
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(presentationSchemaForDatasets([]AIDataset{
		{Ref: "dataset_a", Key: "products.performance"},
		{Ref: "dataset_b", Key: "revenue.trends"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("provider schema must not expand based on dataset-specific enum values")
	}
	for _, unsupportedConstraint := range []string{`"maxItems"`, `"minItems"`} {
		if strings.Contains(string(first), unsupportedConstraint) {
			t.Fatalf("provider schema unexpectedly contains %s", unsupportedConstraint)
		}
	}
	for _, datasetSpecificValue := range []string{"dataset_a", "dataset_b", "active_products_count"} {
		if strings.Contains(string(first), datasetSpecificValue) {
			t.Fatalf("provider schema should not contain dataset-specific value %q", datasetSpecificValue)
		}
	}
	if !strings.Contains(string(first), `"enum"`) {
		t.Fatal("presentation schema should constrain component types to the registered catalogue")
	}
}

func TestValidatePresentationOmitsInvalidDatasetReferences(t *testing.T) {
	presentation, limitations, err := validatePresentation(presentationResponse{
		Version: uiPresentationVersion,
		Blocks: []UIBlock{
			{ID: "summary", Type: "text", Content: "Revenue is stable."},
			{
				ID: "chart", Type: "chart", Title: "Revenue trend",
				DatasetRef: "model-invented-ref", DataKey: "time_series",
				ChartType: "line", XKey: "label",
				Series: []AIVisualSeries{{Key: "paid_revenue_minor", Label: "Paid revenue"}},
			},
		},
	}, []AIDataset{})
	if err != nil {
		t.Fatalf("validate presentation: %v", err)
	}
	if len(presentation.Blocks) != 1 || presentation.Blocks[0].ID != "summary" {
		t.Fatalf("unexpected validated blocks: %#v", presentation.Blocks)
	}
	if len(limitations) != 1 || !strings.Contains(limitations[0], "presentation components were omitted") {
		t.Fatalf("expected a concise limitation for the invalid dataset reference, got %#v", limitations)
	}
}

func TestValidatePresentationNormalizesIDsAndPreservesSafeNarrative(t *testing.T) {
	presentation, _, err := validatePresentation(presentationResponse{
		Version: uiPresentationVersion,
		Blocks: []UIBlock{
			{Type: "TEXT", Content: "Revenue is stable."},
			{ID: "duplicate", Type: "text", Content: "Orders are stable."},
			{ID: "duplicate", Type: "unsupported_widget", Content: "Review product performance."},
		},
	}, nil)
	if err != nil {
		t.Fatalf("validate presentation: %v", err)
	}
	if len(presentation.Blocks) != 3 {
		t.Fatalf("validated blocks = %d, want 3", len(presentation.Blocks))
	}
	if presentation.Blocks[0].ID != "block-1" || presentation.Blocks[0].Type != "text" {
		t.Fatalf("first block was not normalized: %#v", presentation.Blocks[0])
	}
	if presentation.Blocks[2].ID != "duplicate-2" || presentation.Blocks[2].Type != "text" {
		t.Fatalf("safe narrative fallback was not normalized: %#v", presentation.Blocks[2])
	}
}

func TestValidatePresentationNormalizesDatasetReferencesAndFields(t *testing.T) {
	dataset := AIDataset{
		Ref: "dataset_products",
		Key: "products.performance",
		Data: json.RawMessage(`{
			"active_products_count": 20,
			"best_selling": [{"product_name":"Classic Shirt","units_sold":7,"revenue_minor":12000}]
		}`),
	}
	presentation, limitations, err := validatePresentation(presentationResponse{
		Version: uiPresentationVersion,
		Blocks: []UIBlock{
			{ID: "summary", Type: "text", Content: "Review these products."},
			{ID: "products", Type: "product_list", DatasetRef: dataset.Key},
			{
				ID: "metrics", Type: "metric_grid", DatasetRef: dataset.Key,
				Metrics: []UIBlockMetric{{MetricKey: "active_products_count"}},
			},
			{ID: "insight", Type: "insight", Title: "Product focus", DatasetRef: dataset.Key},
			{ID: "link", Type: "action_link", Destination: "product"},
		},
	}, []AIDataset{dataset})
	if err != nil {
		t.Fatalf("validate presentation: %v", err)
	}
	if len(limitations) != 0 {
		t.Fatalf("unexpected limitations: %#v", limitations)
	}
	if len(presentation.Blocks) != 5 {
		t.Fatalf("validated blocks = %d, want 5", len(presentation.Blocks))
	}
	if got := presentation.Blocks[1].DatasetRef; got != dataset.Ref {
		t.Fatalf("product list dataset ref = %q, want %q", got, dataset.Ref)
	}
	if got := presentation.Blocks[1].Title; got != "Best-selling products" {
		t.Fatalf("product list title = %q", got)
	}
	if metric := presentation.Blocks[2].Metrics[0]; metric.DatasetRef != dataset.Ref || metric.Label == "" || metric.Format != "count" {
		t.Fatalf("metric was not normalized and validated: %#v", metric)
	}
	if got := presentation.Blocks[3].Content; got != "Product focus" {
		t.Fatalf("insight content = %q", got)
	}
	if got := presentation.Blocks[4].Destination; got != "products" {
		t.Fatalf("action destination = %q, want products", got)
	}
}

func TestValidatePresentationHydratesOnlyRegisteredMetrics(t *testing.T) {
	dataset := AIDataset{
		Ref: "dataset_products",
		Key: "products.performance",
		Data: json.RawMessage(`{
			"active_products_count": 20,
			"best_selling": []
		}`),
	}
	presentation, limitations, err := validatePresentation(presentationResponse{
		Version: uiPresentationVersion,
		Blocks: []UIBlock{
			{ID: "summary", Type: "text", Content: "Review these products."},
			{
				ID: "metrics", Type: "metric_grid", Title: "Product metrics",
				Metrics: []UIBlockMetric{{
					Label: "Active products", DatasetRef: dataset.Ref, MetricKey: "active_products_count",
				}},
			},
		},
	}, []AIDataset{dataset})
	if err != nil {
		t.Fatalf("validate presentation: %v", err)
	}
	if len(limitations) != 0 {
		t.Fatalf("unexpected limitations: %#v", limitations)
	}
	if got := presentation.Blocks[1].Metrics[0].Format; got != "count" {
		t.Fatalf("metric format = %q, want count", got)
	}

	presentation, limitations, err = validatePresentation(presentationResponse{
		Version: uiPresentationVersion,
		Blocks: []UIBlock{
			{ID: "summary", Type: "text", Content: "Review these products."},
			{
				ID: "metrics", Type: "metric_grid", Title: "Product metrics",
				Metrics: []UIBlockMetric{{
					Label: "Invented", DatasetRef: dataset.Ref, MetricKey: "invented.value",
				}},
			},
		},
	}, []AIDataset{dataset})
	if err != nil {
		t.Fatalf("validate presentation with invalid metric: %v", err)
	}
	if len(presentation.Blocks) != 1 || len(limitations) != 1 {
		t.Fatalf("invalid metric was not safely omitted: blocks=%#v limitations=%#v", presentation.Blocks, limitations)
	}
}

func TestFilterUngroundedNarrativeKeepsVerifiedComponents(t *testing.T) {
	dataset := AIDataset{
		Ref: "dataset_products",
		Key: "products.performance",
		Data: json.RawMessage(`{
			"active_products_count": 20,
			"best_selling": [{"product_name":"Classic Shirt","units_sold":7,"revenue_minor":12000}]
		}`),
	}
	presentation, limitations := filterUngroundedPresentationText(
		UIPresentation{
			Version: uiPresentationVersion,
			Blocks: []UIBlock{
				{ID: "text", Type: "text", Content: "This product sold 999 units."},
				{ID: "products", Type: "product_list", DatasetRef: dataset.Ref, Title: "Best sellers", DataKey: "best_selling"},
			},
		},
		"What were my best-selling products?",
		[]AIDataset{dataset},
		"Verified product data is available below.",
	)
	if len(presentation.Blocks) != 2 {
		t.Fatalf("filtered blocks = %d, want fallback narrative and verified list", len(presentation.Blocks))
	}
	if presentation.Blocks[0].ID != "verified-summary" || presentation.Blocks[1].Type != "product_list" {
		t.Fatalf("unexpected filtered blocks: %#v", presentation.Blocks)
	}
	if len(limitations) != 1 {
		t.Fatalf("limitations = %#v, want one unsupported-numerical-claim note", limitations)
	}
}

func TestStreamTextChunksPreservesUTF8AndOrder(t *testing.T) {
	const input = "Revenue increased 📈; café orders rose."
	var chunks []string
	if err := streamTextChunks(input, 5, func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(chunks, ""); got != input {
		t.Fatalf("reassembled text = %q, want %q", got, input)
	}
	for _, chunk := range chunks {
		if !json.Valid([]byte(`"` + chunk + `"`)) {
			t.Fatalf("chunk is not valid UTF-8/JSON string content: %q", chunk)
		}
	}
}
