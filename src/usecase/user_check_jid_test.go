package usecase

// SAYWHAT-PATCH: user-check-jid. /user/check must hand back the phone JID
// WhatsApp registered the number under, not the typed digits and never an
// @lid, and must fail — not answer "not on WhatsApp" — when the lookup itself
// fails. saywhat builds chats from that JID and tells the user "could not
// check" on an error. Resolution itself is upstream's ResolveOnWhatsapp.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
)

type fakeWhatsappLookup struct {
	queries  []string
	answer   []types.IsOnWhatsAppResponse
	err      error
	info     map[types.JID]types.UserInfo
	infoErr  error
	infoAsks int
}

func (f *fakeWhatsappLookup) IsOnWhatsApp(_ context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
	f.queries = append(f.queries, phones...)
	return f.answer, f.err
}

func (f *fakeWhatsappLookup) GetUserInfo(_ context.Context, _ []types.JID) (map[types.JID]types.UserInfo, error) {
	f.infoAsks++
	return f.info, f.infoErr
}

func check(t *testing.T, lookup *fakeWhatsappLookup, phone string) (domainUser.CheckResponse, error) {
	t.Helper()
	return checkOnWhatsApp(lookup, types.NewJID(phone, types.DefaultUserServer))
}

// Mexico: the typed 52… number is registered as 521…. The response carries
// the canonical JID, without the device part WhatsApp may attach.
func TestUserCheckReturnsTheCanonicalJIDForARegisteredNumber(t *testing.T) {
	lookup := &fakeWhatsappLookup{answer: []types.IsOnWhatsAppResponse{{
		Query: "+525512345678", JID: types.JID{User: "5215512345678", Server: types.DefaultUserServer, Device: 3}, IsIn: true,
	}}}

	response, err := check(t, lookup, "525512345678")

	require.NoError(t, err)
	assert.Equal(t, []string{"+525512345678"}, lookup.queries)
	assert.True(t, response.IsOnWhatsApp)
	assert.Equal(t, "5215512345678@s.whatsapp.net", response.JID)

	body, err := json.Marshal(response)
	require.NoError(t, err)
	assert.JSONEq(t, `{"is_on_whatsapp":true,"jid":"5215512345678@s.whatsapp.net"}`, string(body))
}

// What whatsmeow actually answers: it queries in LID addressing mode, so JID
// is the @lid and the phone form arrives as PhoneNumber.
func TestUserCheckReturnsThePhoneJIDWhenWhatsAppAnswersWithALID(t *testing.T) {
	lookup := &fakeWhatsappLookup{answer: []types.IsOnWhatsAppResponse{{
		Query:       "+525512345678",
		JID:         types.NewJID("148812093993177", types.HiddenUserServer),
		PhoneNumber: types.NewJID("5215512345678", types.DefaultUserServer),
		IsIn:        true,
	}}}

	response, err := check(t, lookup, "525512345678")

	require.NoError(t, err)
	assert.True(t, response.IsOnWhatsApp)
	assert.Equal(t, "5215512345678@s.whatsapp.net", response.JID)
}

// Registered, but WhatsApp gave no phone form: the @lid is never handed out
// as the jid, since opening it would start a second chat. Upstream confirms
// the typed number through GetUserInfo instead, and that phone JID is what
// comes back.
func TestUserCheckNeverReturnsALIDAsTheJID(t *testing.T) {
	typed := types.NewJID("525512345678", types.DefaultUserServer)
	lookup := &fakeWhatsappLookup{
		answer: []types.IsOnWhatsAppResponse{{Query: "+525512345678", JID: types.NewJID("148812093993177", types.HiddenUserServer), IsIn: true}},
		info:   map[types.JID]types.UserInfo{typed: {LID: types.NewJID("148812093993177", types.HiddenUserServer)}},
	}

	response, err := check(t, lookup, "525512345678")

	require.NoError(t, err)
	assert.True(t, response.IsOnWhatsApp)
	assert.Equal(t, "525512345678@s.whatsapp.net", response.JID)
}

func TestUserCheckOmitsTheJIDForAnUnregisteredNumber(t *testing.T) {
	lookup := &fakeWhatsappLookup{answer: []types.IsOnWhatsAppResponse{
		{Query: "+15550000000", JID: types.NewJID("15550000000", types.DefaultUserServer), IsIn: false},
	}}

	response, err := check(t, lookup, "15550000000")

	require.NoError(t, err)
	assert.False(t, response.IsOnWhatsApp)
	assert.Empty(t, response.JID)

	body, err := json.Marshal(response)
	require.NoError(t, err)
	assert.JSONEq(t, `{"is_on_whatsapp":false}`, string(body))
}

// A failed lookup — of either query upstream makes — must surface as a
// pkgError the REST layer renders non-200, never as is_on_whatsapp:false.
func TestUserCheckFailsWhenTheLookupFails(t *testing.T) {
	cases := map[string]*fakeWhatsappLookup{
		"IsOnWhatsApp error":            {err: errors.New("info query timed out")},
		"empty answer, GetUserInfo err": {answer: []types.IsOnWhatsAppResponse{}, infoErr: errors.New("usync timed out")},
	}
	for name, lookup := range cases {
		t.Run(name, func(t *testing.T) {
			response, err := check(t, lookup, "525512345678")

			require.Error(t, err)
			var generic pkgError.GenericError
			require.ErrorAs(t, err, &generic, "must be a pkgError so PanicIfNeeded renders the envelope")
			assert.GreaterOrEqual(t, generic.StatusCode(), 400)
			assert.False(t, response.IsOnWhatsApp)
			assert.Empty(t, response.JID)
		})
	}
}

// A blank phone used to fall through to the non-user branch and answer true.
// Upstream now rejects it as an invalid JID before anything is sent.
func TestUserCheckRejectsABlankPhone(t *testing.T) {
	lookup := &fakeWhatsappLookup{}
	service := serviceUser{whatsappLookup: lookup}

	_, err := service.IsOnWhatsApp(context.Background(), domainUser.CheckRequest{Phone: "  "})

	var invalid pkgError.InvalidJID
	require.ErrorAs(t, err, &invalid)
	assert.Empty(t, lookup.queries, "nothing is sent to WhatsApp")
}
