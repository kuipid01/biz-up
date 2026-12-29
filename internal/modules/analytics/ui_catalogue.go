package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kuipid01/bizup/internal/platform/cache"
)

const (
	uiComponentCatalogueVersion = "1.0"
	uiPresentationVersion       = "1.0"
	maxPresentationBlocks       = 12
	maxPresentationInputBytes   = 32 * 1024
	maxDatasetSummaryBytes      = 4 * 1024
)

var blockIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type uiFieldDefinition struct {
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Description   string   `json:"description,omitempty"`
	AllowedValues []string `json:"allowed_values,omitempty"`
}

type uiComponentDefinition struct {
	Type               string              `json:"type"`
	Description        string              `json:"description"`
	RequiredFields     []uiFieldDefinition `json:"required_fields"`
	OptionalFields     []uiFieldDefinition `json:"optional_fields,omitempty"`
	AllowedValues      map[string][]string `json:"allowed_values,omitempty"`
	RequiresDatasetRef bool                `json:"requires_dataset_ref"`
	Example            json.RawMessage     `json:"example"`
	SchemaVersion      string              `json:"schema_version"`
}

type uiComponentCatalogue struct {
	Version    string                  `json:"version"`
	Components []uiComponentDefinition `json:"components"`
}

type presentationResponse struct {
	Version string    `json:"version"`
	Blocks  []UIBlock `json:"blocks"`
}

var (
	componentCatalogueOnce sync.Once
	componentCatalogueRaw  []byte
	componentCatalogueErr  error
)

func uiComponentCatalogueJSON(ctx context.Context, sharedCache *cache.Client) ([]byte, error) {
	componentCatalogueOnce.Do(func() {
		catalogue := uiComponentCatalogue{
			Version:    uiComponentCatalogueVersion,
			Components: uiComponentDefinitions(),
		}
		componentCatalogueRaw, componentCatalogueErr = json.Marshal(catalogue)
	})
	if componentCatalogueErr != nil {
		return nil, componentCatalogueErr
	}
	if sharedCache == nil {
		return append([]byte(nil), componentCatalogueRaw...), nil
	}
	return cache.Load(
		ctx, sharedCache, "analytics:ui-component-catalogue:"+uiComponentCatalogueVersion,
		func([]byte) time.Duration { return 24 * time.Hour },
		func(context.Context) ([]byte, bool, error) {
			return append([]byte(nil), componentCatalogueRaw...), true, nil
		},
	)
}

func uiComponentDefinitions() []uiComponentDefinition {
	field := func(name, kind, description string, allowed ...string) uiFieldDefinition {
		return uiFieldDefinition{Name: name, Type: kind, Description: description, AllowedValues: allowed}
	}
	example := func(value string) json.RawMessage {
		return json.RawMessage(value)
	}
	return []uiComponentDefinition{
		{
			Type: "text", Description: "Short narrative text grounded in retrieved analytics.",
			RequiredFields:     []uiFieldDefinition{field("content", "string", "Narrative text; no authoritative values.")},
			RequiresDatasetRef: false, Example: example(`{"id":"b1","type":"text","content":"Orders are strongest on weekends."}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "metric_grid", Description: "A compact group of backend-hydrated metric cards.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Grid heading."),
				field("metrics", "array<metric>", "One to six verified metric references."),
			},
			OptionalFields:     []uiFieldDefinition{field("dataset_ref", "dataset_ref", "Default dataset reference for its metrics.")},
			RequiresDatasetRef: true, Example: example(`{"id":"b2","type":"metric_grid","title":"Business performance","metrics":[{"label":"Paid revenue","dataset_ref":"dataset_revenue_summary","metric_key":"paid_revenue.current"}]}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "chart", Description: "A chart hydrated from an approved dataset array.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Chart title."),
				field("dataset_ref", "dataset_ref", "Reference returned for this investigation."),
				field("data_key", "string", "Approved array key in the referenced dataset."),
				field("chart_type", "enum", "Chart style.", "line", "bar"),
				field("x_key", "string", "Approved x-axis field."),
				field("series", "array<series>", "One to four approved numeric fields."),
			},
			RequiresDatasetRef: true, Example: example(`{"id":"b3","type":"chart","title":"Revenue trend","dataset_ref":"dataset_revenue_trends","data_key":"time_series","chart_type":"line","x_key":"label","series":[{"key":"paid_revenue_minor","label":"Paid revenue"}]}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "table", Description: "A small table hydrated from an approved dataset array.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Table title."),
				field("dataset_ref", "dataset_ref", "Reference returned for this investigation."),
				field("data_key", "string", "Approved array key in the referenced dataset."),
				field("columns", "array<string>", "Approved fields to display."),
			},
			RequiresDatasetRef: true, Example: example(`{"id":"b4","type":"table","title":"Sales channels","dataset_ref":"dataset_revenue_channels","data_key":"by_channel","columns":["label","amount_minor","count"]}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "insight", Description: "A concise observation or hypothesis tied to verified analytics.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Insight heading."),
				field("content", "string", "Interpretation; distinguish hypotheses from facts."),
				field("dataset_ref", "dataset_ref", "Supporting retrieved dataset."),
			},
			OptionalFields:     []uiFieldDefinition{field("category", "string", "Insight category."), field("metric_key", "string", "Optional supporting metric.")},
			RequiresDatasetRef: true, Example: example(`{"id":"b5","type":"insight","title":"Sales concentration","content":"The leading channel accounts for the largest share.","dataset_ref":"dataset_revenue_channels","category":"growth"}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "comparison", Description: "A comparison of verified current and previous-period metrics.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Comparison heading."),
				field("dataset_ref", "dataset_ref", "Dataset containing comparison values."),
				field("metrics", "array<metric>", "One to four metrics with previous-period values."),
			},
			RequiresDatasetRef: true, Example: example(`{"id":"b6","type":"comparison","title":"Compared with the previous period","dataset_ref":"dataset_revenue_summary","metrics":[{"label":"Paid revenue","dataset_ref":"dataset_revenue_summary","metric_key":"paid_revenue.current"}]}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "product_list", Description: "A ranked list of products from aggregated performance rows.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "List title."),
				field("dataset_ref", "dataset_ref", "Products performance dataset."),
				field("data_key", "string", "Approved product rows.", "best_selling", "worst_performing"),
			},
			OptionalFields:     []uiFieldDefinition{field("max_items", "integer", "Maximum displayed rows.")},
			RequiresDatasetRef: true, Example: example(`{"id":"b7","type":"product_list","title":"Top products","dataset_ref":"dataset_products_performance","data_key":"best_selling","max_items":5}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "customer_list", Description: "An aggregate customer-segment list; customer-level personal data is not available to the model.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "List title."),
				field("dataset_ref", "dataset_ref", "Customer retention dataset."),
				field("data_key", "string", "Approved aggregate segment rows.", "segments"),
			},
			OptionalFields:     []uiFieldDefinition{field("max_items", "integer", "Maximum displayed segments.")},
			RequiresDatasetRef: true, Example: example(`{"id":"b8","type":"customer_list","title":"Customer segments","dataset_ref":"dataset_customers_retention","data_key":"segments","max_items":6}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "funnel", Description: "The verified order lifecycle funnel.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Funnel title."),
				field("dataset_ref", "dataset_ref", "Orders status dataset."),
				field("data_key", "string", "Approved funnel array.", "funnel"),
			},
			RequiresDatasetRef: true, Example: example(`{"id":"b9","type":"funnel","title":"Order funnel","dataset_ref":"dataset_orders_status","data_key":"funnel"}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "callout", Description: "A brief status or limitation note.",
			RequiredFields: []uiFieldDefinition{
				field("content", "string", "Short note."),
				field("tone", "enum", "Visual emphasis.", "info", "success", "warning"),
			},
			OptionalFields:     []uiFieldDefinition{field("title", "string", "Optional heading."), field("dataset_ref", "dataset_ref", "Optional supporting dataset.")},
			RequiresDatasetRef: false, Example: example(`{"id":"b10","type":"callout","title":"Data note","tone":"info","content":"No profit data is available."}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "action_link", Description: "A safe internal Bizup navigation link; external URLs are not accepted.",
			RequiredFields: []uiFieldDefinition{
				field("label", "string", "Link label."),
				field("destination", "enum", "Internal route key.", "analytics", "orders", "products", "customers", "inbox", "fulfillment"),
			},
			RequiresDatasetRef: false, Example: example(`{"id":"b11","type":"action_link","label":"Review orders","destination":"orders"}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "follow_up", Description: "An analytics-only suggested next question.",
			RequiredFields:     []uiFieldDefinition{field("question", "string", "A concise business analytics question.")},
			RequiresDatasetRef: false, Example: example(`{"id":"b12","type":"follow_up","question":"Which channel had the most paid orders?"}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
		{
			Type: "report_card", Description: "An executive summary card backed by one or more retrieved datasets.",
			RequiredFields: []uiFieldDefinition{
				field("title", "string", "Report heading."),
				field("content", "string", "Concise summary without unsupported numbers."),
				field("dataset_refs", "array<dataset_ref>", "One to three supporting datasets."),
			},
			RequiresDatasetRef: true, Example: example(`{"id":"b13","type":"report_card","title":"Weekly overview","content":"Paid revenue improved while pending orders remain an area to monitor.","dataset_refs":["dataset_revenue_summary","dataset_orders_summary"]}`),
			SchemaVersion: uiComponentCatalogueVersion,
		},
	}
}

func presentationSchemaForDatasets(_ []AIDataset) map[string]any {
	metricItem := map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"label":       map[string]any{"type": "STRING"},
			"dataset_ref": map[string]any{"type": "STRING"},
			"metric_key":  map[string]any{"type": "STRING"},
			"format":      map[string]any{"type": "STRING"},
		},
		"required": []string{"label", "dataset_ref", "metric_key"},
	}
	seriesItem := map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"key":   map[string]any{"type": "STRING"},
			"label": map[string]any{"type": "STRING"},
		},
		"required": []string{"key", "label"},
	}
	block := map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"id":           map[string]any{"type": "STRING"},
			"type":         map[string]any{"type": "STRING", "enum": uiComponentTypes()},
			"title":        map[string]any{"type": "STRING"},
			"content":      map[string]any{"type": "STRING"},
			"dataset_ref":  map[string]any{"type": "STRING"},
			"dataset_refs": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
			"metric_key":   map[string]any{"type": "STRING"},
			"data_key":     map[string]any{"type": "STRING"},
			"format":       map[string]any{"type": "STRING"},
			"chart_type":   map[string]any{"type": "STRING"},
			"x_key":        map[string]any{"type": "STRING"},
			"series":       map[string]any{"type": "ARRAY", "items": seriesItem},
			"columns":      map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}},
			"metrics":      map[string]any{"type": "ARRAY", "items": metricItem},
			"category":     map[string]any{"type": "STRING"},
			"tone":         map[string]any{"type": "STRING"},
			"destination":  map[string]any{"type": "STRING"},
			"label":        map[string]any{"type": "STRING"},
			"question":     map[string]any{"type": "STRING"},
			"max_items":    map[string]any{"type": "INTEGER"},
		},
		"required": []string{"id", "type"},
	}
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"version": map[string]any{"type": "STRING"},
			"blocks":  map[string]any{"type": "ARRAY", "items": block},
		},
		"required": []string{"version", "blocks"},
	}
}

func uiComponentTypes() []string {
	definitions := uiComponentDefinitions()
	types := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		types = append(types, definition.Type)
	}
	return types
}

func normalizePresentationBlock(block UIBlock, datasets []AIDataset) UIBlock {
	block.Type = strings.ToLower(strings.TrimSpace(block.Type))
	block.Title = strings.TrimSpace(block.Title)
	block.Content = strings.TrimSpace(block.Content)
	block.DatasetRef = resolveDatasetRef(block.DatasetRef, datasets)
	for index := range block.DatasetRefs {
		block.DatasetRefs[index] = resolveDatasetRef(block.DatasetRefs[index], datasets)
	}
	for index := range block.Metrics {
		metric := &block.Metrics[index]
		metric.DatasetRef = resolveDatasetRef(metric.DatasetRef, datasets)
		if metric.DatasetRef == "" {
			metric.DatasetRef = block.DatasetRef
		}
		if metric.DatasetRef == "" {
			metric.DatasetRef = datasetRefForMetric(metric.MetricKey, datasets)
		}
		if dataset, ok := datasetForRef(metric.DatasetRef, datasets); ok {
			metric.MetricKey = normalizeMetricKey(metric.MetricKey, dataset)
		}
		if strings.TrimSpace(metric.Label) == "" {
			metric.Label = presentationFieldLabel(metric.MetricKey)
		}
	}

	switch block.Type {
	case "metric_grid":
		if block.Title == "" {
			block.Title = "Key metrics"
		}
		if block.DatasetRef == "" && block.MetricKey != "" {
			block.DatasetRef = datasetRefForMetric(block.MetricKey, datasets)
		}
		if len(block.Metrics) == 0 && block.MetricKey != "" {
			block.Metrics = []UIBlockMetric{{
				Label: block.Title, DatasetRef: block.DatasetRef, MetricKey: block.MetricKey,
			}}
		}
		if len(block.Metrics) == 0 && block.DatasetRef != "" {
			if dataset, ok := datasetForRef(block.DatasetRef, datasets); ok {
				definition := datasetRegistry[dataset.Key]
				for _, key := range sortedKeys(definition.MetricFormats) {
					if datasetHasMetric(dataset.Data, key) {
						block.Metrics = append(block.Metrics, UIBlockMetric{
							Label: presentationFieldLabel(key), DatasetRef: dataset.Ref, MetricKey: key,
						})
					}
					if len(block.Metrics) == 6 {
						break
					}
				}
			}
		}
	case "chart", "table":
		if block.Title == "" {
			block.Title = "Analytics " + block.Type
		}
		if block.DataKey != "" && block.XKey == "" {
			if dataset, ok := datasetForRef(block.DatasetRef, datasets); ok {
				block.XKey = datasetRegistry[dataset.Key].VisualData[block.DataKey].XKey
			}
		}
		for index := range block.Series {
			if strings.TrimSpace(block.Series[index].Label) == "" {
				block.Series[index].Label = presentationFieldLabel(block.Series[index].Key)
			}
		}
	case "product_list":
		if block.Title == "" {
			block.Title = "Best-selling products"
		}
		if block.DatasetRef == "" {
			block.DatasetRef = datasetRefForKey("products.performance", datasets)
		}
		if block.DataKey == "" {
			block.DataKey = "best_selling"
		}
	case "customer_list":
		if block.Title == "" {
			block.Title = "Customer segments"
		}
		if block.DatasetRef == "" {
			block.DatasetRef = datasetRefForKey("customers.retention", datasets)
		}
		if block.DataKey == "" {
			block.DataKey = "segments"
		}
	case "funnel":
		if block.Title == "" {
			block.Title = "Order funnel"
		}
		if block.DatasetRef == "" {
			block.DatasetRef = datasetRefForKey("orders.status", datasets)
		}
		if block.DataKey == "" {
			block.DataKey = "funnel"
		}
	case "insight":
		if block.Title == "" {
			block.Title = "Business insight"
		}
		if block.Content == "" && block.Title != "Business insight" {
			block.Content = block.Title
		}
		if block.DatasetRef == "" {
			block.DatasetRef = datasetRefForMetric(block.MetricKey, datasets)
		}
		if block.DatasetRef == "" && len(datasets) == 1 {
			block.DatasetRef = datasets[0].Ref
		}
		if dataset, ok := datasetForRef(block.DatasetRef, datasets); ok {
			block.MetricKey = normalizeMetricKey(block.MetricKey, dataset)
		}
	case "comparison":
		if block.Title == "" {
			block.Title = "Period comparison"
		}
		if block.DatasetRef == "" && len(block.Metrics) > 0 {
			block.DatasetRef = block.Metrics[0].DatasetRef
		}
		if dataset, ok := datasetForRef(block.DatasetRef, datasets); ok {
			for index := range block.Metrics {
				block.Metrics[index].MetricKey = normalizeMetricKey(block.Metrics[index].MetricKey, dataset)
			}
		}
	case "callout":
		if block.Content == "" && block.Title != "" {
			block.Content = block.Title
		}
		if block.Tone != "info" && block.Tone != "success" && block.Tone != "warning" {
			block.Tone = "info"
		}
	case "action_link":
		block.Destination = normalizeActionDestination(block.Destination)
		if block.Label == "" {
			block.Label = "Open analytics"
		}
	case "report_card":
		if block.Title == "" {
			block.Title = "Business report"
		}
		if block.Content == "" && block.Title != "Business report" {
			block.Content = block.Title
		}
		if len(block.DatasetRefs) == 0 && block.DatasetRef != "" {
			block.DatasetRefs = []string{block.DatasetRef}
		}
		if len(block.DatasetRefs) == 0 && len(datasets) == 1 {
			block.DatasetRefs = []string{datasets[0].Ref}
		}
	}
	return block
}

func resolveDatasetRef(ref string, datasets []AIDataset) string {
	ref = strings.TrimSpace(ref)
	for _, dataset := range datasets {
		if ref == dataset.Ref || ref == dataset.Key {
			return dataset.Ref
		}
	}
	return ref
}

func datasetForRef(ref string, datasets []AIDataset) (AIDataset, bool) {
	for _, dataset := range datasets {
		if dataset.Ref == ref {
			return dataset, true
		}
	}
	return AIDataset{}, false
}

func datasetRefForKey(key string, datasets []AIDataset) string {
	for _, dataset := range datasets {
		if dataset.Key == key {
			return dataset.Ref
		}
	}
	return ""
}

func datasetRefForMetric(metricKey string, datasets []AIDataset) string {
	metricKey = strings.TrimSuffix(strings.TrimSpace(metricKey), ".current")
	var match string
	for _, dataset := range datasets {
		if _, ok := datasetRegistry[dataset.Key].MetricFormats[metricKey]; ok {
			if match != "" {
				return ""
			}
			match = dataset.Ref
		}
	}
	return match
}

func normalizeMetricKey(metricKey string, dataset AIDataset) string {
	metricKey = strings.TrimSpace(metricKey)
	if _, ok := datasetRegistry[dataset.Key].MetricFormats[metricKey]; ok {
		return metricKey
	}
	baseKey := strings.TrimSuffix(metricKey, ".current")
	if _, ok := datasetRegistry[dataset.Key].MetricFormats[baseKey]; ok {
		return baseKey
	}
	return metricKey
}

func datasetHasMetric(data json.RawMessage, metricKey string) bool {
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return false
	}
	var value any = decoded
	for _, part := range strings.Split(metricKey, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return false
		}
		value, ok = object[part]
		if !ok || value == nil {
			return false
		}
	}
	_, isNumber := value.(float64)
	return isNumber
}

func presentationFieldLabel(value string) string {
	value = strings.NewReplacer("_", " ", ".", " ").Replace(strings.TrimSpace(value))
	if value == "" {
		return "Metric"
	}
	runes := []rune(value)
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

func normalizeActionDestination(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "analytics", "dashboard":
		return "analytics"
	case "orders", "order":
		return "orders"
	case "products", "product", "catalog", "catalogue":
		return "products"
	case "customers", "customer":
		return "customers"
	case "inbox":
		return "inbox"
	case "fulfillment", "fulfilment", "delivery":
		return "fulfillment"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func validatePresentation(response presentationResponse, datasets []AIDataset) (UIPresentation, []string, error) {
	if response.Version != uiPresentationVersion {
		return UIPresentation{}, nil, fmt.Errorf("unsupported UI presentation version %q", response.Version)
	}
	if len(response.Blocks) == 0 || len(response.Blocks) > maxPresentationBlocks {
		return UIPresentation{}, nil, fmt.Errorf("presentation must contain between 1 and %d blocks", maxPresentationBlocks)
	}
	byRef := make(map[string]AIDataset, len(datasets))
	for _, dataset := range datasets {
		byRef[dataset.Ref] = dataset
	}
	seenIDs := make(map[string]struct{}, len(response.Blocks))
	blocks := make([]UIBlock, 0, len(response.Blocks))
	limitations := make([]string, 0)
	rejectionReasons := make([]string, 0)
	omittedBlock := false
	for index, block := range response.Blocks {
		block.ID = strings.TrimSpace(block.ID)
		if !blockIDPattern.MatchString(block.ID) {
			block.ID = fmt.Sprintf("block-%d", index+1)
		}
		if _, exists := seenIDs[block.ID]; exists {
			baseID := block.ID
			for suffix := 2; ; suffix++ {
				candidate := fmt.Sprintf("%s-%d", baseID, suffix)
				if _, exists := seenIDs[candidate]; !exists {
					block.ID = candidate
					break
				}
			}
		}
		seenIDs[block.ID] = struct{}{}
		block = normalizePresentationBlock(block, datasets)
		if block.Type == "text" && block.Content == "" {
			block.Content = block.Title
		}
		if !containsString(uiComponentTypes(), block.Type) && block.Content != "" {
			block.Type = "text"
		}
		if len([]rune(block.Title)) > 100 || len([]rune(block.Content)) > 1600 {
			omittedBlock = true
			rejectionReasons = append(rejectionReasons, fmt.Sprintf("block %d exceeded its text field limit", index+1))
			continue
		}
		block, valid, limitation := validateUIBlock(block, byRef)
		if !valid {
			omittedBlock = true
			rejectionReasons = append(rejectionReasons, fmt.Sprintf("block %d: %s", index+1, limitation))
			continue
		}
		blocks = append(blocks, block)
	}
	if len(blocks) == 0 {
		return UIPresentation{}, limitations, fmt.Errorf("presentation contains no valid blocks: %s", strings.Join(rejectionReasons, "; "))
	}
	if omittedBlock {
		limitations = append(limitations, "Some presentation components were omitted because they did not match the verified data.")
	}
	return UIPresentation{Version: uiPresentationVersion, Blocks: blocks}, limitations, nil
}

func validateUIBlock(block UIBlock, datasets map[string]AIDataset) (UIBlock, bool, string) {
	invalid := func(message string) (UIBlock, bool, string) { return block, false, message }
	validText := func(value string, required bool, limit int) bool {
		return (!required || strings.TrimSpace(value) != "") && len([]rune(value)) <= limit
	}
	getDataset := func(ref string) (AIDataset, datasetDefinition, bool) {
		dataset, ok := datasets[ref]
		if !ok {
			return AIDataset{}, datasetDefinition{}, false
		}
		definition, ok := datasetRegistry[dataset.Key]
		return dataset, definition, ok
	}
	switch block.Type {
	case "text":
		if !validText(block.Content, true, 1600) {
			return invalid("A text block was omitted because its content was empty or too long.")
		}
	case "metric_grid":
		if !validText(block.Title, true, 100) || len(block.Metrics) == 0 || len(block.Metrics) > 6 {
			return invalid("A metric grid was omitted because its title or metrics were invalid.")
		}
		for index := range block.Metrics {
			metric := &block.Metrics[index]
			_, definition, ok := getDataset(metric.DatasetRef)
			if !ok || !validText(metric.Label, true, 80) {
				return invalid("A metric grid was omitted because it referenced an unavailable dataset or label.")
			}
			format, allowed := definition.MetricFormats[metric.MetricKey]
			if !allowed {
				return invalid("A metric grid was omitted because it referenced an unavailable metric.")
			}
			metric.Format = format
		}
	case "chart", "table":
		dataset, definition, ok := getDataset(block.DatasetRef)
		if !ok || !validText(block.Title, true, 100) {
			return invalid("A visualization was omitted because its title or dataset reference was invalid.")
		}
		data, allowed := definition.VisualData[block.DataKey]
		if !allowed || block.XKey != data.XKey || !datasetHasArray(dataset.Data, block.DataKey) {
			return invalid("A visualization was omitted because it referenced unavailable dataset fields.")
		}
		if block.Type == "chart" {
			if block.ChartType != "line" && block.ChartType != "bar" || len(block.Series) == 0 || len(block.Series) > 4 {
				return invalid("A chart was omitted because its chart type or series were invalid.")
			}
			for _, series := range block.Series {
				if !containsString(data.Series, series.Key) || !validText(series.Label, true, 80) {
					return invalid("A chart was omitted because it selected unavailable metric fields.")
				}
			}
			block.Columns = nil
		} else {
			if len(block.Columns) == 0 || len(block.Columns) > 6 {
				return invalid("A table was omitted because its columns were invalid.")
			}
			for _, column := range block.Columns {
				if column != data.XKey && !containsString(data.Series, column) {
					return invalid("A table was omitted because it selected unavailable fields.")
				}
			}
			block.Series, block.ChartType = nil, ""
		}
	case "insight":
		if !validText(block.Title, true, 100) || !validText(block.Content, true, 1600) {
			return invalid("An insight was omitted because its title or content was invalid.")
		}
		if _, _, ok := getDataset(block.DatasetRef); !ok {
			return invalid("An insight was omitted because it referenced a dataset not retrieved for this request.")
		}
		if block.MetricKey != "" {
			_, definition, _ := getDataset(block.DatasetRef)
			if _, ok := definition.MetricFormats[block.MetricKey]; !ok {
				return invalid("An insight was omitted because its metric was unavailable.")
			}
		}
	case "comparison":
		if !validText(block.Title, true, 100) || len(block.Metrics) == 0 || len(block.Metrics) > 4 {
			return invalid("A comparison was omitted because its title or metrics were invalid.")
		}
		dataset, definition, ok := getDataset(block.DatasetRef)
		if !ok {
			return invalid("A comparison was omitted because it referenced a dataset not retrieved for this request.")
		}
		for index := range block.Metrics {
			metric := &block.Metrics[index]
			if metric.DatasetRef != block.DatasetRef || !validText(metric.Label, true, 80) {
				return invalid("A comparison was omitted because a metric reference was invalid.")
			}
			format, allowed := definition.MetricFormats[metric.MetricKey]
			if !allowed {
				return invalid("A comparison was omitted because it referenced an unavailable metric.")
			}
			if !datasetMetricHasPrevious(dataset, metric.MetricKey) {
				return invalid("A comparison was omitted because previous-period values were unavailable.")
			}
			metric.Format = format
		}
	case "product_list", "customer_list", "funnel":
		dataset, definition, ok := getDataset(block.DatasetRef)
		if !ok || !validText(block.Title, true, 100) {
			return invalid("A data list was omitted because its title or dataset reference was invalid.")
		}
		expected := map[string]map[string]map[string]bool{
			"product_list":  {"products.performance": {"best_selling": true, "worst_performing": true}},
			"customer_list": {"customers.retention": {"segments": true}},
			"funnel":        {"orders.status": {"funnel": true}},
		}
		if !expected[block.Type][dataset.Key][block.DataKey] || !datasetHasArray(dataset.Data, block.DataKey) {
			return invalid("A data list was omitted because it referenced unavailable aggregate fields.")
		}
		if block.MaxItems == 0 {
			block.MaxItems = 6
		}
		if block.MaxItems < 1 || block.MaxItems > min(8, definition.MaxRows) {
			return invalid("A data list was omitted because its row limit was invalid.")
		}
	case "callout":
		if !validText(block.Content, true, 800) || !containsString([]string{"info", "success", "warning"}, block.Tone) {
			return invalid("A callout was omitted because its content or tone was invalid.")
		}
		if block.DatasetRef != "" {
			if _, _, ok := getDataset(block.DatasetRef); !ok {
				return invalid("A callout was omitted because it referenced a dataset not retrieved for this request.")
			}
		}
	case "action_link":
		if !validText(block.Label, true, 100) ||
			!containsString([]string{"analytics", "orders", "products", "customers", "inbox", "fulfillment"}, block.Destination) {
			return invalid("An action link was omitted because its destination was not an approved Bizup route.")
		}
	case "follow_up":
		if !validText(block.Question, true, 200) || !isAnalyticsQuestion(strings.ToLower(block.Question)) {
			return invalid("A follow-up was omitted because it was not a supported analytics question.")
		}
	case "report_card":
		if !validText(block.Title, true, 100) || !validText(block.Content, true, 1600) ||
			len(block.DatasetRefs) == 0 || len(block.DatasetRefs) > 3 {
			return invalid("A report card was omitted because its title, content, or sources were invalid.")
		}
		unique := make(map[string]struct{}, len(block.DatasetRefs))
		for _, ref := range block.DatasetRefs {
			if _, ok := datasets[ref]; !ok {
				return invalid("A report card was omitted because it referenced a dataset not retrieved for this request.")
			}
			if _, exists := unique[ref]; exists {
				return invalid("A report card was omitted because it repeated a dataset reference.")
			}
			unique[ref] = struct{}{}
		}
	default:
		return invalid("A block with an unknown component type was omitted.")
	}
	return block, true, ""
}

func datasetMetricHasPrevious(dataset AIDataset, metricKey string) bool {
	if !strings.HasSuffix(metricKey, ".current") {
		return false
	}
	previousKey := strings.TrimSuffix(metricKey, ".current") + ".previous"
	var decoded map[string]any
	if err := json.Unmarshal(dataset.Data, &decoded); err != nil {
		return false
	}
	value := any(decoded)
	for _, part := range strings.Split(previousKey, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return false
		}
		value, ok = object[part]
		if !ok || value == nil {
			return false
		}
	}
	return true
}

func compactDatasetsForPresentation(datasets []AIDataset) ([]map[string]any, error) {
	summaries := make([]map[string]any, 0, len(datasets))
	for _, dataset := range datasets {
		var decoded any
		if err := json.Unmarshal(dataset.Data, &decoded); err != nil {
			return nil, fmt.Errorf("decode dataset %s summary: %w", dataset.Key, err)
		}
		summary := map[string]any{
			"ref": dataset.Ref, "key": dataset.Key, "domain": dataset.Domain,
			"description": dataset.Description, "metrics": dataset.Metrics,
			"available_fields": datasetFields(dataset),
			"verified_summary": compactDatasetValue(decoded, "", 0),
		}
		encoded, err := json.Marshal(summary)
		if err != nil {
			return nil, fmt.Errorf("encode dataset %s summary: %w", dataset.Key, err)
		}
		if len(encoded) > maxDatasetSummaryBytes {
			return nil, fmt.Errorf("dataset %s summary exceeds the %d byte limit", dataset.Key, maxDatasetSummaryBytes)
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

func datasetFields(dataset AIDataset) []string {
	definition, ok := datasetRegistry[dataset.Key]
	if !ok {
		return nil
	}
	fields := make([]string, 0, len(definition.MetricFormats)+len(definition.VisualData)*3)
	fields = append(fields, sortedKeys(definition.MetricFormats)...)
	for _, dataKey := range sortedKeys(definition.VisualData) {
		fields = append(fields, dataKey)
		visual := definition.VisualData[dataKey]
		fields = append(fields, visual.XKey)
		fields = append(fields, visual.Series...)
	}
	sort.Strings(fields)
	result := fields[:0]
	for _, field := range fields {
		if field != "" && (len(result) == 0 || result[len(result)-1] != field) {
			result = append(result, field)
		}
	}
	return result
}

func compactDatasetValue(value any, key string, depth int) any {
	if depth > 5 {
		return nil
	}
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		keys := make([]string, 0, len(typed))
		for childKey := range typed {
			keys = append(keys, childKey)
		}
		sort.Strings(keys)
		for _, childKey := range keys {
			lower := strings.ToLower(childKey)
			if strings.Contains(lower, "email") || strings.Contains(lower, "phone") ||
				strings.HasSuffix(lower, "_id") || lower == "image_url" || lower == "avatar_url" {
				continue
			}
			result[childKey] = compactDatasetValue(typed[childKey], childKey, depth+1)
		}
		return result
	case []any:
		limit := min(len(typed), 3)
		result := make([]any, 0, limit)
		for _, item := range typed[:limit] {
			result = append(result, compactDatasetValue(item, key, depth+1))
		}
		return result
	case string:
		runes := []rune(typed)
		if len(runes) > 160 {
			return string(runes[:160])
		}
		return typed
	default:
		return typed
	}
}

func presentationPrompt(catalogue []byte, question string, context analyzeContext, datasets []map[string]any, metrics []aiMetricDefinition, limitations []string) ([]byte, error) {
	dynamic, err := json.Marshal(struct {
		Question          string               `json:"question"`
		Context           analyzeContext       `json:"reporting_context"`
		Datasets          []map[string]any     `json:"verified_dataset_summaries"`
		MetricDefinitions []aiMetricDefinition `json:"metric_definitions"`
		Limitations       []string             `json:"data_limitations"`
	}{question, context, datasets, metrics, limitations})
	if err != nil {
		return nil, fmt.Errorf("encode presentation input: %w", err)
	}
	var prompt bytes.Buffer
	prompt.WriteString("Approved Bizup UI component catalogue:\n")
	prompt.Write(catalogue)
	prompt.WriteString("\n\nInvestigation data:\n")
	prompt.Write(dynamic)
	return prompt.Bytes(), nil
}

func presentationToLegacy(presentation UIPresentation) (string, string, []AIInsightItem, []string, []AIVisual) {
	headline := ""
	summaries := make([]string, 0)
	insights := make([]AIInsightItem, 0)
	followups := make([]string, 0)
	visuals := make([]AIVisual, 0)
	for _, block := range presentation.Blocks {
		switch block.Type {
		case "text":
			if headline == "" {
				headline = firstSentence(block.Content, 120)
			}
			summaries = append(summaries, block.Content)
		case "report_card":
			if headline == "" {
				headline = block.Title
			}
			summaries = append(summaries, block.Content)
		case "insight":
			insights = append(insights, AIInsightItem{
				Category: block.Category, Title: block.Title, Detail: block.Content,
				Metric: block.MetricKey, DatasetRefs: []string{block.DatasetRef},
			})
		case "follow_up":
			followups = append(followups, block.Question)
		case "metric_grid":
			for _, metric := range block.Metrics {
				visuals = append(visuals, AIVisual{
					Kind: "metric_card", Title: metric.Label, DatasetRef: metric.DatasetRef,
					MetricKey: metric.MetricKey, Format: metric.Format,
				})
			}
		case "chart", "table":
			visuals = append(visuals, AIVisual{
				Kind: block.Type, Title: block.Title, DatasetRef: block.DatasetRef,
				DataKey: block.DataKey, ChartType: block.ChartType, XKey: block.XKey,
				Series: block.Series, Columns: block.Columns,
			})
		case "funnel":
			visuals = append(visuals, AIVisual{
				Kind: "table", Title: block.Title, DatasetRef: block.DatasetRef,
				DataKey: block.DataKey, XKey: "label", Columns: []string{"label", "count", "rate_percent"},
			})
		}
	}
	if headline == "" {
		headline = "Business analytics"
	}
	return headline, strings.Join(summaries, "\n\n"), insights, followups, visuals
}

func deterministicPresentation(
	summary string,
	datasets []AIDataset,
	visuals []AIVisual,
	followups []string,
) UIPresentation {
	blocks := []UIBlock{{ID: "summary", Type: "text", Content: summary}}
	metricsByDataset := make(map[string][]UIBlockMetric)
	for _, visual := range visuals {
		switch visual.Kind {
		case "metric_card":
			metricsByDataset[visual.DatasetRef] = append(metricsByDataset[visual.DatasetRef], UIBlockMetric{
				Label: visual.Title, DatasetRef: visual.DatasetRef, MetricKey: visual.MetricKey,
				Format: visual.Format,
			})
		case "chart", "table":
			blocks = append(blocks, UIBlock{
				ID: fmt.Sprintf("visual-%d", len(blocks)+1), Type: visual.Kind, Title: visual.Title,
				DatasetRef: visual.DatasetRef, DataKey: visual.DataKey, ChartType: visual.ChartType,
				XKey: visual.XKey, Series: visual.Series, Columns: visual.Columns,
			})
		}
	}
	for _, dataset := range datasets {
		metrics := metricsByDataset[dataset.Ref]
		if len(metrics) == 0 {
			continue
		}
		blocks = append(blocks, UIBlock{
			ID: fmt.Sprintf("metrics-%d", len(blocks)+1), Type: "metric_grid",
			Title: dataset.Domain + " metrics", DatasetRef: dataset.Ref, Metrics: metrics,
		})
	}
	for _, question := range followups {
		blocks = append(blocks, UIBlock{
			ID: fmt.Sprintf("follow-up-%d", len(blocks)+1), Type: "follow_up", Question: question,
		})
		if len(blocks) >= maxPresentationBlocks {
			break
		}
	}
	return UIPresentation{Version: uiPresentationVersion, Blocks: blocks}
}

func firstSentence(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	if index := strings.IndexAny(value, ".!?"); index >= 0 {
		value = value[:index+1]
	}
	runes := []rune(value)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return value
}

func streamTextChunks(value string, size int, emit func(string) error) error {
	if size < 1 {
		return fmt.Errorf("chunk size must be positive")
	}
	for len(value) > 0 {
		end := min(size, len(value))
		for end > 0 && !utf8.ValidString(value[:end]) {
			end--
		}
		if end == 0 {
			_, width := utf8.DecodeRuneInString(value)
			if width == 0 {
				break
			}
			end = width
		}
		if err := emit(value[:end]); err != nil {
			return err
		}
		value = value[end:]
	}
	return nil
}
