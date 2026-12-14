package whatsapp

import "errors"

var ErrWhatsAppNotConnected = errors.New("WhatsApp connection not established")
var ErrWhatsAppTokenExpired = errors.New("WhatsApp connection token has expired")
