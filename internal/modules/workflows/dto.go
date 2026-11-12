package workflows

type CreateRiderInput struct {
	Name        string   `json:"name" validate:"required,max=120"`
	Phone       string   `json:"phone" validate:"required,max=40"`
	Email       string   `json:"email"`
	ZoneIDs     []string `json:"zone_ids"`
	Zones       []string `json:"zones"`
	FeeMinor    int64    `json:"fee_minor"`
	Channel     string   `json:"channel"`
	IsActive    *bool    `json:"is_active"`
	IsAvailable *bool    `json:"is_available"`
}

type UpdateRiderInput struct {
	Name        *string   `json:"name"`
	Phone       *string   `json:"phone"`
	Email       *string   `json:"email"`
	ZoneIDs     *[]string `json:"zone_ids"`
	Zones       *[]string `json:"zones"`
	FeeMinor    *int64    `json:"fee_minor"`
	Channel     *string   `json:"channel"`
	IsActive    *bool     `json:"is_active"`
	IsAvailable *bool     `json:"is_available"`
}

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
