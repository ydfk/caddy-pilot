package main

import (
	"strings"

	"go-fiber-starter/internal/api/auth"
	"go-fiber-starter/internal/api/basicauth"
	"go-fiber-starter/internal/api/caddy"
	"go-fiber-starter/internal/api/certificate"
	"go-fiber-starter/internal/api/configversion"
	"go-fiber-starter/internal/api/dashboard"
	"go-fiber-starter/internal/api/dnsprovider"
	"go-fiber-starter/internal/api/logs"
	"go-fiber-starter/internal/api/proxysite"
	"go-fiber-starter/internal/api/systeminfo"
	"go-fiber-starter/internal/caddygen"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/logger"
	buildversion "go-fiber-starter/pkg/version"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humafiber"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	fiberLogger "github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/valyala/fasthttp"
)

func newApp() *fiber.App {
	// 文件本身仍限制为 128 MiB，额外空间仅供 multipart 边界和表单头使用。
	const uploadBodyLimit = service.MaxCaddyUploadSize + (1 << 20)
	app := fiber.New(fiber.Config{BodyLimit: uploadBodyLimit})
	app.Server().HeaderReceived = func(header *fasthttp.RequestHeader) fasthttp.RequestConfig {
		path, _, _ := strings.Cut(string(header.RequestURI()), "?")
		if header.IsPost() && path == caddy.UploadPath {
			return fasthttp.RequestConfig{MaxRequestBodySize: uploadBodyLimit}
		}
		return fasthttp.RequestConfig{MaxRequestBodySize: fiber.DefaultBodyLimit}
	}
	app.Use(recover.New())
	app.Get(caddygen.SourceCheckPath+":key", func(ctx fiber.Ctx) error {
		if !ctx.RequestCtx().RemoteIP().IsLoopback() || !service.AllowTransportPeer(ctx.Params("key"), ctx.Get("X-Pilot-Peer")) {
			return ctx.SendStatus(403)
		}
		return ctx.SendStatus(204)
	})
	app.Use(cors.New())
	app.Use(fiberLogger.New(fiberLogger.Config{
		Format: "${ip} ${status} ${latency} ${method} ${path}\n",
		Stream: logger.GetFiberLogWriter(),
	}))

	humaConfig := huma.DefaultConfig("CaddyPilot API", buildversion.Current)
	humaConfig.Info.Description = "基于 Fiber v3 与 Huma 的 OpenAPI 3.1 code-first API"
	humaConfig.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		auth.BearerAuthScheme: {
			Type:         "http",
			Scheme:       "bearer",
			BearerFormat: "JWT",
		},
	}
	humaAPI := humafiber.New(app, humaConfig)
	humaAPI.UseMiddleware(auth.NewAuthMiddleware(humaAPI))
	auth.RegisterRoutes(humaAPI)
	basicauth.RegisterRoutes(humaAPI)
	proxysite.RegisterRoutes(humaAPI)
	caddy.RegisterRoutes(humaAPI)
	certificate.RegisterRoutes(humaAPI)
	configversion.RegisterRoutes(humaAPI)
	dashboard.RegisterRoutes(humaAPI)
	dnsprovider.RegisterRoutes(humaAPI)
	logs.RegisterRoutes(humaAPI)
	systeminfo.RegisterRoutes(humaAPI)
	return app
}
