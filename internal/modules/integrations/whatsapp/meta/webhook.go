package meta

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Payload is the webhook envelope Meta posts to the callback URL.
type Payload struct {
	Object string  `json:"object"`
	Entry  []Entry `json:"entry"`
}

type Entry struct {
	ID      string   `json:"id"`
	Changes []Change `json:"changes"`
}

type Change struct {
	Field string `json:"field"`
	Value Value  `json:"value"`
}

type Value struct {
	MessagingProduct string      `json:"messaging_product"`
	Metadata         Metadata    `json:"metadata"`
	Contacts         []Contact   `json:"contacts"`
	Messages         []Message   `json:"messages"`
	Statuses         []Status    `json:"statuses"`
	Errors           []ErrorItem `json:"errors"`
}

type Metadata struct {
	DisplayPhoneNumber string `json:"display_phone_number"`
	PhoneNumberID      string `json:"phone_number_id"`
}

type Contact struct {
	Profile Profile `json:"profile"`
	WAID    string  `json:"wa_id"`
}

type Profile struct {
	Name string `json:"name"`
}

type Message struct {
	From        string        `json:"from"`
	ID          string        `json:"id"`
	Timestamp   string        `json:"timestamp"`
	Type        string        `json:"type"`
	Text        *TextBody     `json:"text"`
	Image       *MediaBody    `json:"image"`
	Video       *MediaBody    `json:"video"`
	Audio       *MediaBody    `json:"audio"`
	Document    *MediaBody    `json:"document"`
	Sticker     *MediaBody    `json:"sticker"`
	Button      *ButtonBody   `json:"button"`
	Interactive *Interactive  `json:"interactive"`
	Location    *LocationBody `json:"location"`
	Reaction    *ReactionBody `json:"reaction"`
	Errors      []ErrorItem   `json:"errors"`
}

type TextBody struct {
	Body string `json:"body"`
}

type MediaBody struct {
	ID       string `json:"id"`
	MimeType string `json:"mime_type"`
	Caption  string `json:"caption"`
	Filename string `json:"filename"`
}

// MediaMetadata returns canonical provider media fields for webhook ingestion.
// The assistant receives this metadata without depending on Meta payload types.
func (m Message) MediaMetadata() (mediaID, kind, mimeType, filename, caption string, ok bool) {
	mediaBody, mediaKind := m.media()
	if mediaBody == nil || strings.TrimSpace(mediaBody.ID) == "" {
		return "", "", "", "", "", false
	}
	return strings.TrimSpace(mediaBody.ID), normalizeMetaMediaKind(mediaKind), strings.TrimSpace(mediaBody.MimeType),
		strings.TrimSpace(mediaBody.Filename), strings.TrimSpace(mediaBody.Caption), true
}

// canonicalKind maps provider-specific names into the assistant's canonical
// message kinds while preserving stickers as a distinct attachment type.
func normalizeMetaMediaKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image", "audio", "video", "document", "sticker":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return ""
	}
}

type ButtonBody struct {
	Text    string `json:"text"`
	Payload string `json:"payload"`
}

type Interactive struct {
	Type        string         `json:"type"`
	ButtonReply *InteractiveID `json:"button_reply"`
	ListReply   *InteractiveID `json:"list_reply"`
}

type InteractiveID struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type LocationBody struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Name      string  `json:"name"`
	Address   string  `json:"address"`
}

type ReactionBody struct {
	Emoji string `json:"emoji"`
}

type Status struct {
	ID          string      `json:"id"`
	Status      string      `json:"status"`
	Timestamp   string      `json:"timestamp"`
	RecipientID string      `json:"recipient_id"`
	Errors      []ErrorItem `json:"errors"`
}

type ErrorItem struct {
	Code      int    `json:"code"`
	Title     string `json:"title"`
	Message   string `json:"message"`
	ErrorData struct {
		Details string `json:"details"`
	} `json:"error_data"`
}

// ParsePayload decodes a webhook body.
func ParsePayload(raw []byte) (*Payload, error) {
	var payload Payload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode whatsapp webhook payload: %w", err)
	}
	return &payload, nil
}

// ValidateSignature checks the X-Hub-Signature-256 header against the raw
// request body, which must be the exact bytes Meta sent (not re-encoded JSON).
func ValidateSignature(rawBody []byte, signatureHeader, appSecret string) bool {
	if strings.TrimSpace(appSecret) == "" {
		return false
	}
	header := strings.TrimSpace(signatureHeader)
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	received := strings.TrimPrefix(header, prefix)
	if received == "" {
		return false
	}

	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))

	return hmac.Equal([]byte(expected), []byte(received))
}

// VerifyChallenge validates Meta's subscription handshake.
func VerifyChallenge(mode, token, expectedToken, challenge string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), "subscribe") &&
		strings.TrimSpace(expectedToken) != "" &&
		token == expectedToken &&
		strings.TrimSpace(challenge) != ""
}

// Body returns the displayable text for a message: the text body, a media
// caption, a quick-reply title, or a location summary. Reactions return "".
func (m Message) Body() string {
	switch m.Type {
	case "text":
		if m.Text != nil {
			return strings.TrimSpace(m.Text.Body)
		}
	case "image":
		if m.Image != nil {
			return strings.TrimSpace(firstNonEmpty(m.Image.Caption, "[image]"))
		}
	case "video":
		if m.Video != nil {
			return strings.TrimSpace(firstNonEmpty(m.Video.Caption, "[video]"))
		}
	case "audio":
		if m.Audio != nil {
			return "[audio]"
		}
	case "document":
		if m.Document != nil {
			return strings.TrimSpace(firstNonEmpty(m.Document.Caption, m.Document.Filename, "[document]"))
		}
	case "sticker":
		if m.Sticker != nil {
			return "[sticker]"
		}
	case "button":
		if m.Button != nil {
			return strings.TrimSpace(m.Button.Text)
		}
	case "interactive":
		if m.Interactive != nil {
			if m.Interactive.ButtonReply != nil {
				return strings.TrimSpace(m.Interactive.ButtonReply.Title)
			}
			if m.Interactive.ListReply != nil {
				return strings.TrimSpace(m.Interactive.ListReply.Title)
			}
		}
	case "location":
		if m.Location != nil {
			if m.Location.Name != "" || m.Location.Address != "" {
				return strings.TrimSpace(strings.Join(nonEmpty(m.Location.Name, m.Location.Address), " - "))
			}
			return fmt.Sprintf("Location: %.6f, %.6f", m.Location.Latitude, m.Location.Longitude)
		}
	case "reaction":
		return ""
	}
	return ""
}

// MediaAttachment returns the media ID, coarse media type and caption when the
// message carries an attachment.
func (m Message) MediaAttachment() (mediaID, mediaType, caption string, ok bool) {
	media, kind := m.media()
	if media == nil || media.ID == "" {
		return "", "", "", false
	}
	return media.ID, kind, strings.TrimSpace(media.Caption), true
}

func (m Message) media() (*MediaBody, string) {
	switch m.Type {
	case "image":
		return m.Image, "image"
	case "video":
		return m.Video, "video"
	case "audio":
		return m.Audio, "audio"
	case "document":
		return m.Document, "document"
	case "sticker":
		return m.Sticker, "sticker"
	default:
		return nil, ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func nonEmpty(values ...string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			result = append(result, strings.TrimSpace(value))
		}
	}
	return result
}
