package user

import (
	"mime/multipart"

	"go.mau.fi/whatsmeow/types"
)

type InfoRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type InfoResponseDataDevice struct {
	User   string
	Agent  uint8
	Device string
	Server string
	AD     string
}

type InfoResponseData struct {
	Name         string                   `json:"name"`
	VerifiedName string                   `json:"verified_name"`
	Status       string                   `json:"status"`
	PictureID    string                   `json:"picture_id"`
	Devices      []InfoResponseDataDevice `json:"devices"`
}

type InfoResponse struct {
	Data          []InfoResponseData `json:"data"`
	ResolvedPhone string             `json:"resolved_phone,omitempty"`
	ResolvedLID   string             `json:"resolved_lid,omitempty"`
}

type AvatarRequest struct {
	Phone       string `json:"phone" query:"phone"`
	IsPreview   bool   `json:"is_preview" query:"is_preview"`
	IsCommunity bool   `json:"is_community" query:"is_community"`
}

type AvatarResponse struct {
	URL  string `json:"url"`
	ID   string `json:"id"`
	Type string `json:"type"`
}

type MyPrivacySettingResponse struct {
	GroupAdd     string `json:"group_add"`
	LastSeen     string `json:"last_seen"`
	Status       string `json:"status"`
	Profile      string `json:"profile"`
	ReadReceipts string `json:"read_receipts"`
}

type MyListGroupsResponse struct {
	Data []types.GroupInfo `json:"data"`
}

type MyListNewsletterResponse struct {
	Data []types.NewsletterMetadata `json:"data"`
}

type ChangeAvatarRequest struct {
	Avatar *multipart.FileHeader `json:"avatar" form:"avatar"`
}

type MyListContactsResponse struct {
	Data []MyListContactsResponseData `json:"data"`
}

type MyListContactsResponseData struct {
	JID  types.JID `json:"jid"`
	Name string    `json:"name"`
	// PhoneJID is the phone-number form of an @lid JID, from the local LID
	// store. Chats are keyed by phone JID, so opening a contact by its @lid
	// would start a second chat. Empty for phone entries and unmapped LIDs.
	// SAYWHAT-PATCH: contacts-phone-jid.
	PhoneJID string `json:"phone_jid,omitempty"`
}

// MyListContactsDetailedResponse lists the device's person contacts with each
// contact-store name in its own field, so a client can tell the name saved in
// the address book from the contact's own push name or business name.
type MyListContactsDetailedResponse struct {
	Data []MyListContactsDetailedData `json:"data"`
}

type MyListContactsDetailedData struct {
	JID          string `json:"jid"`
	LID          string `json:"lid,omitempty"`
	FullName     string `json:"full_name,omitempty"`
	FirstName    string `json:"first_name,omitempty"`
	PushName     string `json:"push_name,omitempty"`
	BusinessName string `json:"business_name,omitempty"`
}

type ChangePushNameRequest struct {
	PushName string `json:"push_name" form:"push_name"`
}

type CheckRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type CheckResponse struct {
	IsOnWhatsApp bool `json:"is_on_whatsapp"`
	// JID is the canonical address WhatsApp answered with, which can differ
	// from the typed digits (Mexico 52→521, Argentina 54→549, Brazil's ninth
	// digit). Set only when IsOnWhatsApp is true for a user number.
	// SAYWHAT-PATCH: user-check-jid.
	JID string `json:"jid,omitempty"`
}

type SubscribePresenceRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type SubscribePresenceResponse struct {
	Subscribed bool   `json:"subscribed"`
	JID        string `json:"jid"`
}

type BlockRequest struct {
	Phone string `json:"phone" form:"phone"`
}

type BlocklistItem struct {
	LID    string `json:"lid"`
	PN     string `json:"pn,omitempty"`
	Active *bool  `json:"active"`
}

type BlocklistResponse struct {
	Data []BlocklistItem `json:"data"`
}

type BusinessProfileRequest struct {
	Phone string `json:"phone" query:"phone"`
}

type BusinessProfileCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type BusinessProfileHoursConfig struct {
	DayOfWeek string `json:"day_of_week"`
	Mode      string `json:"mode"`
	OpenTime  string `json:"open_time"`
	CloseTime string `json:"close_time"`
}

type BusinessProfileResponse struct {
	JID                   string                       `json:"jid"`
	Email                 string                       `json:"email"`
	Address               string                       `json:"address"`
	Categories            []BusinessProfileCategory    `json:"categories"`
	ProfileOptions        map[string]string            `json:"profile_options"`
	BusinessHoursTimeZone string                       `json:"business_hours_timezone"`
	BusinessHours         []BusinessProfileHoursConfig `json:"business_hours"`
}
