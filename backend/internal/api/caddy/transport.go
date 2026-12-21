package caddy

import (
	"context"

	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/db"

	"github.com/danielgtaylor/huma/v2"
)

type TransportInput struct{ Body service.TransportDraft }
type TransportOutput struct {
	Body struct {
		Registries map[string][]string           `json:"registries"`
		Draft      service.TransportDraft        `json:"draft"`
		Status     map[string]service.DDNSStatus `json:"status"`
		Modules    service.TransportModules      `json:"modules"`
	}
}

func Transport(ctx context.Context, _ *struct{}) (*TransportOutput, error) {
	draft, err := service.LoadTransport(db.DB.WithContext(ctx))
	if err != nil {
		return nil, huma.Error500InternalServerError("无法读取代理草稿，请检查数据库和加密密钥")
	}
	output := &TransportOutput{}
	output.Body.Registries = caddygen.RegistryHosts
	output.Body.Draft = draft
	output.Body.Modules = service.CurrentTransportModules()
	output.Body.Status = service.TransportStatus(draft.Rules)
	return output, nil
}

func SaveTransport(ctx context.Context, input *TransportInput) (*TransportOutput, error) {
	if err := service.SaveTransport(ctx, db.DB, input.Body); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return Transport(ctx, nil)
}

type TransportTestInput struct {
	Body struct {
		ID string `json:"id"`
	}
}
type TransportTestOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

func TestTransportConnection(ctx context.Context, input *TransportTestInput) (*TransportTestOutput, error) {
	msg, err := service.TestTransportConnection(ctx, db.DB, input.Body.ID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	output := &TransportTestOutput{}
	output.Body.Message = msg
	return output, nil
}

func RefreshDDNS(ctx context.Context, _ *struct{}) (*TransportOutput, error) {
	if err := service.RefreshActiveAllowLists(ctx, db.DB, true); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return Transport(ctx, nil)
}
