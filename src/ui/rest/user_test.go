package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SAYWHAT-PATCH: user-check-jid.
type checkUserServiceStub struct {
	domainUser.IUserUsecase
	response domainUser.CheckResponse
	err      error
}

func (stub *checkUserServiceStub) IsOnWhatsApp(_ context.Context, _ domainUser.CheckRequest) (domainUser.CheckResponse, error) {
	return stub.response, stub.err
}

func getUserCheck(t *testing.T, service domainUser.IUserUsecase) (int, map[string]any) {
	t.Helper()
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestUser(app, service)

	response, err := app.Test(httptest.NewRequest("GET", "/user/check?phone=525512345678", nil))
	require.NoError(t, err)
	raw, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	return response.StatusCode, body
}

func TestUserCheckRouteReturnsTheJID(t *testing.T) {
	status, body := getUserCheck(t, &checkUserServiceStub{
		response: domainUser.CheckResponse{IsOnWhatsApp: true, JID: "5215512345678@s.whatsapp.net"},
	})

	require.Equal(t, fiber.StatusOK, status)
	assert.Equal(t, map[string]any{"is_on_whatsapp": true, "jid": "5215512345678@s.whatsapp.net"}, body["results"])
}

// A failed lookup is an error envelope, never a 200 saying false.
func TestUserCheckRouteRendersALookupFailureAsAnError(t *testing.T) {
	status, body := getUserCheck(t, &checkUserServiceStub{
		err: pkgError.InternalServerError("could not check whether +525512345678 is on WhatsApp: timed out"),
	})

	assert.Equal(t, fiber.StatusInternalServerError, status)
	assert.Equal(t, "INTERNAL_SERVER_ERROR", body["code"])
	assert.NotContains(t, body, "results")
}

type detailedContactsServiceStub struct {
	domainUser.IUserUsecase
	calls  int
	device *whatsapp.DeviceInstance
}

func (s *detailedContactsServiceStub) MyListContactsDetailed(ctx context.Context) (domainUser.MyListContactsDetailedResponse, error) {
	s.calls++
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.MyListContactsDetailedResponse{Data: []domainUser.MyListContactsDetailedData{
		{JID: "628123456789@s.whatsapp.net", FullName: "Alice Example", PushName: "Ali"},
	}}, nil
}

type userServiceWithoutDetailedContacts struct {
	domainUser.IUserUsecase
}

func TestUserMyListContactsDetailedIsNotRegisteredWithoutTheCapability(t *testing.T) {
	app := fiber.New()
	InitRestUser(app, userServiceWithoutDetailedContacts{})

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/user/my/contacts/detailed", nil))
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestUserMyListContactsDetailedUsesTheRequestDevice(t *testing.T) {
	device := whatsapp.NewDeviceInstance("device-a", nil, nil)
	service := &detailedContactsServiceStub{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("device", device)
		return c.Next()
	})
	InitRestUser(app, service)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/user/my/contacts/detailed", nil))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, 1, service.calls)
	assert.Same(t, device, service.device)

	var envelope struct {
		Code    string                                    `json:"code"`
		Message string                                    `json:"message"`
		Results domainUser.MyListContactsDetailedResponse `json:"results"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	assert.Equal(t, "SUCCESS", envelope.Code)
	assert.Equal(t, "Success get detailed contacts", envelope.Message)
	require.Len(t, envelope.Results.Data, 1)
	assert.Equal(t, "Alice Example", envelope.Results.Data[0].FullName)
	assert.Equal(t, "Ali", envelope.Results.Data[0].PushName)
}

type blocklistServiceStub struct {
	domainUser.IUserUsecase
	device *whatsapp.DeviceInstance
	action string
	phone  string
}

func (s *blocklistServiceStub) MyBlocklist(ctx context.Context) (domainUser.BlocklistResponse, error) {
	s.action = "list"
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.BlocklistResponse{Data: []domainUser.BlocklistItem{}}, nil
}

func (s *blocklistServiceStub) Block(ctx context.Context, request domainUser.BlockRequest) (domainUser.BlocklistResponse, error) {
	s.action, s.phone = "block", request.Phone
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.BlocklistResponse{Data: []domainUser.BlocklistItem{{LID: "101@lid", Active: new(true)}}}, nil
}

func (s *blocklistServiceStub) Unblock(ctx context.Context, request domainUser.BlockRequest) (domainUser.BlocklistResponse, error) {
	s.action, s.phone = "unblock", request.Phone
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainUser.BlocklistResponse{Data: []domainUser.BlocklistItem{{LID: "101@lid"}}}, nil
}

func TestBlocklistRoutesUseSelectedDeviceAndReturnOperationResult(t *testing.T) {
	device := whatsapp.NewDeviceInstance("device-b", nil, nil)
	service := &blocklistServiceStub{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("device", device)
		return c.Next()
	})
	InitRestUser(app, service)
	for _, tc := range []struct{ method, path, action, body, phone, data string }{
		{http.MethodGet, "/user/my/blocklist", "list", "", "", "[]"},
		{http.MethodPost, "/user/block", "block", `{"phone":"+628123456789"}`, "+628123456789", `[{"lid":"101@lid","active":true}]`},
		{http.MethodPost, "/user/unblock", "unblock", `{"phone":"101@lid"}`, "101@lid", `[{"lid":"101@lid","active":null}]`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Same(t, device, service.device)
			require.Equal(t, tc.action, service.action)
			require.Equal(t, tc.phone, service.phone)
			var envelope struct {
				Results struct{ Data json.RawMessage }
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
			assert.JSONEq(t, tc.data, string(envelope.Results.Data))
		})
	}
}

func TestBlocklistRoutesRejectInvalidRequests(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestUser(app, usecase.NewUserService(nil))
	for _, path := range []string{"/user/block", "/user/unblock"} {
		for _, body := range []string{`{"phone":"100@g.us"}`, `{"phone":"123@newsletter"}`, "{"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			resp.Body.Close()
		}
	}
}
