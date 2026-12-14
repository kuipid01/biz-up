package workflows

type ConnectProviderInput struct {
	Name        string         `json:"name"`
	Credentials map[string]any `json:"credentials"`
}

type DiscoverProviderInput struct {
	Credentials map[string]any `json:"credentials"`
}

type TestWorkflowInput struct {
	Sample map[string]any `json:"sample"`
}
