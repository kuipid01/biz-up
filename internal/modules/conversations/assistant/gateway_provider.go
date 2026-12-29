package assistant

import (
	"context"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/ai"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

// GatewayProvider makes every ai.Provider caller pass through the shared
// provider gate. It keeps module-specific usage metering in the existing
// business-scoped billing bridges while centralizing provider capacity.
type GatewayProvider struct {
	provider ai.Provider
	gate     *ProviderGate
}

func NewGatewayProvider(provider ai.Provider, gate *ProviderGate) ai.Provider {
	if provider == nil {
		provider = ai.Unavailable{}
	}
	if gate == nil {
		return provider
	}
	return &GatewayProvider{provider: provider, gate: gate}
}

func (p *GatewayProvider) GenerateStructured(ctx context.Context, req ai.Request) (ai.Response, error) {
	if p == nil || p.provider == nil {
		return ai.Response{}, ai.ErrNotConfigured
	}

	estimated := int64((len(req.SystemInstruction) + len(req.Prompt) + 3) / 4)
	for _, image := range req.Images {
		estimated += int64((len(image.Data) + 3) / 4)
	}
	for _, audio := range req.Audio {
		estimated += int64((len(audio.Data) + 3) / 4)
	}
	if estimated < 1 {
		estimated = 1
	}

	businessID := req.BusinessID
	if businessID == uuid.Nil {
		if parsed, err := uuid.Parse(observability.CorrelationFrom(ctx).BusinessID); err == nil {
			businessID = parsed
		}
	}

	reservation, err := p.gate.AcquireReservationForBusiness(ctx, estimated, businessID)
	if err != nil {
		return ai.Response{}, err
	}
	defer p.gate.ReleaseReservation(reservation)

	response, err := p.provider.GenerateStructured(ctx, req)
	if err == nil {
		if p.gate.db != nil && response.Usage.InputTokens > 0 {
			p.gate.ReconcileReservation(context.WithoutCancel(ctx), reservation, response.Usage.InputTokens)
		}
		return response, nil
	}

	return response, p.gate.ObserveResult(err)
}
