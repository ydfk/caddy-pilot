package main

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-fiber-starter/internal/model/user"
	"go-fiber-starter/internal/service"
	"go-fiber-starter/pkg/config"

	"github.com/google/uuid"
	"github.com/valyala/fasthttp"
)

func TestUploadBodyLimit(t *testing.T) {
	previous := config.Current
	defer func() { config.Current = previous }()
	config.Current.Jwt.Secret = uuid.NewString()
	config.Current.Jwt.Expiration = 60
	account := user.User{}
	account.Id = uuid.New()
	token, err := service.GenerateJWT(&account)
	if err != nil {
		t.Fatal(err)
	}
	app := newApp()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "test.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(make([]byte, 5<<20)); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/caddy/upload", "/api/caddy/validate"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body.Bytes()))
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := app.Test(req)
		if resp != nil {
			defer resp.Body.Close()
		}
		if path == "/api/caddy/upload" {
			// 未启动托管服务时，上传请求应通过表单解析并到达业务处理器。
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("上传未到达处理器，状态码 %d", resp.StatusCode)
			}
		} else if !errors.Is(err, fasthttp.ErrBodyTooLarge) && (resp == nil || resp.StatusCode != http.StatusRequestEntityTooLarge) {
			t.Fatalf("普通接口应拒绝超限请求: %v", err)
		}
	}
}
