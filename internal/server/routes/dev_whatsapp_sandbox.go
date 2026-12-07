package routes

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/conversations"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/platform/observability"
)

// devWhatsAppSandboxDeps groups the dependencies needed by the development-only
// WhatsApp + Gemini AI sandbox so it can replay the real pipeline synchronously.
type devWhatsAppSandboxDeps struct {
	db            *gorm.DB
	conversations *conversations.Service
	ingest        func(context.Context, *whatsapp.NormalizedInboundMessage) error
	process       func(context.Context) (int, error)
	drain         func(context.Context)
	aiAvailable   bool
	aiProvider    string
	aiModel       string
	logger        *slog.Logger
}

type sandboxBusinessSummary struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Currency       string    `json:"currency"`
	ActiveProducts int64     `json:"active_products"`
}

// registerDevWhatsAppSandbox exposes an interactive browser UI and JSON API at
// /dev/whatsapp/sandbox (non-production only) for testing inbound WhatsApp
// messages, store catalogue scans, and Gemini AI replies end to end.
func registerDevWhatsAppSandbox(app *fiber.App, deps devWhatsAppSandboxDeps) {
	app.Get("/dev/whatsapp/sandbox", func(c fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
		return c.SendString(devWhatsAppSandboxHTML)
	})

	app.Get("/dev/whatsapp/sandbox/businesses", func(c fiber.Ctx) error {
		var businesses []models.Business
		if err := deps.db.WithContext(c.Context()).
			Where("status = ?", models.BusinessStatusActive).
			Order("created_at ASC").
			Limit(50).
			Find(&businesses).Error; err != nil {
			return fiber.NewError(http.StatusInternalServerError, err.Error())
		}

		items := make([]sandboxBusinessSummary, 0, len(businesses))
		for _, biz := range businesses {
			var activeCount int64
			_ = deps.db.WithContext(c.Context()).
				Model(&models.Product{}).
				Where("business_id = ? AND status = ?", biz.ID, models.ProductStatusActive).
				Count(&activeCount).Error
			items = append(items, sandboxBusinessSummary{
				ID:             biz.ID,
				Name:           biz.Name,
				Currency:       biz.Currency,
				ActiveProducts: activeCount,
			})
		}

		return c.JSON(fiber.Map{
			"ai_available": deps.aiAvailable,
			"ai_provider":  deps.aiProvider,
			"ai_model":     deps.aiModel,
			"businesses":   items,
		})
	})

	app.Get("/dev/whatsapp/sandbox/conversation", func(c fiber.Ctx) error {
		businessID, err := uuid.Parse(strings.TrimSpace(c.Query("business_id")))
		if err != nil || businessID == uuid.Nil {
			return fiber.NewError(http.StatusBadRequest, "business_id must be a valid UUID")
		}
		from := strings.TrimSpace(c.Query("from"))
		if from == "" {
			return fiber.NewError(http.StatusBadRequest, "from phone is required")
		}

		conv, err := findSandboxConversationByPhone(c.Context(), deps.db, deps.conversations, businessID, from)
		if err != nil {
			return fiber.NewError(http.StatusInternalServerError, err.Error())
		}
		return c.JSON(fiber.Map{"conversation": conv})
	})

	app.Post("/dev/whatsapp/sandbox/status", func(c fiber.Ctx) error {
		var in struct {
			BusinessID     string `json:"business_id"`
			ConversationID string `json:"conversation_id"`
			Status         string `json:"status"`
			HandoverReason string `json:"handover_reason"`
		}
		if err := c.Bind().JSON(&in); err != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid request body")
		}
		businessID, err := uuid.Parse(strings.TrimSpace(in.BusinessID))
		if err != nil || businessID == uuid.Nil {
			return fiber.NewError(http.StatusBadRequest, "business_id must be a valid UUID")
		}
		convID, err := uuid.Parse(strings.TrimSpace(in.ConversationID))
		if err != nil || convID == uuid.Nil {
			return fiber.NewError(http.StatusBadRequest, "conversation_id must be a valid UUID")
		}

		updated, err := deps.conversations.UpdateStatus(c.Context(), businessID, convID, conversations.UpdateConversationStatusDTO{
			Status:         conversations.ConversationStatus(strings.TrimSpace(in.Status)),
			HandoverReason: strings.TrimSpace(in.HandoverReason),
		})
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"conversation": updated})
	})

	app.Post("/dev/whatsapp/sandbox", func(c fiber.Ctx) error {
		var in struct {
			BusinessID string `json:"business_id"`
			From       string `json:"from"`
			Text       string `json:"text"`
		}
		if err := c.Bind().JSON(&in); err != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid request body")
		}
		businessID, err := uuid.Parse(strings.TrimSpace(in.BusinessID))
		if err != nil || businessID == uuid.Nil {
			return fiber.NewError(http.StatusBadRequest, "business_id must be a valid UUID")
		}
		from := strings.TrimSpace(in.From)
		text := strings.TrimSpace(in.Text)
		if from == "" || text == "" {
			return fiber.NewError(http.StatusBadRequest, "from and text are required")
		}

		started := time.Now()
		providerMessageID := "sandbox-" + uuid.NewString()
		deps.logger.Info("Dev WhatsApp sandbox message received",
			"event", "dev.whatsapp.sandbox.started",
			"business_id", businessID.String(),
			"from", observability.MaskPhone(from),
			"provider_message_id", providerMessageID,
		)

		msg := &whatsapp.NormalizedInboundMessage{
			BusinessID:        businessID,
			From:              from,
			Text:              text,
			ProviderMessageID: providerMessageID,
			Direction:         "inbound",
			ReceivedAt:        time.Now().UTC(),
		}

		ctx, cancel := context.WithTimeout(c.Context(), 60*time.Second)
		defer cancel()

		// 1. Save inbound message and emit "message.received" to the outbox.
		if err := deps.ingest(ctx, msg); err != nil {
			return fiber.NewError(http.StatusBadGateway, err.Error())
		}

		// 2. Claim & process pending outbox events (workflows + assistantSink).
		processed, err := deps.process(ctx)
		if err != nil {
			return fiber.NewError(http.StatusInternalServerError, err.Error())
		}

		// 3. Wait for the async AI worker pool to finish scanning the store and
		// writing/dispatching the reply so the sandbox gets the complete trace.
		if deps.drain != nil {
			deps.drain(ctx)
		}

		conv, err := findSandboxConversationByProviderID(ctx, deps.db, deps.conversations, businessID, providerMessageID)
		if err != nil {
			return fiber.NewError(http.StatusInternalServerError, err.Error())
		}

		durationMS := time.Since(started).Milliseconds()
		deps.logger.Info("Dev WhatsApp sandbox message completed",
			"event", "dev.whatsapp.sandbox.completed",
			"business_id", businessID.String(),
			"provider_message_id", providerMessageID,
			"processed_events", processed,
			"duration_ms", durationMS,
		)

		return c.Status(http.StatusOK).JSON(fiber.Map{
			"accepted":            true,
			"processed_events":    processed,
			"duration_ms":         durationMS,
			"ai_available":        deps.aiAvailable,
			"ai_provider":         deps.aiProvider,
			"ai_model":            deps.aiModel,
			"provider_message_id": providerMessageID,
			"conversation":        conv,
		})
	})

	deps.logger.Warn("development WhatsApp AI sandbox exposed", "path", "/dev/whatsapp/sandbox")
}

func findSandboxConversationByProviderID(
	ctx context.Context,
	db *gorm.DB,
	convService *conversations.Service,
	businessID uuid.UUID,
	providerMessageID string,
) (*conversations.Conversation, error) {
	var msg conversations.ConversationMessage
	err := db.WithContext(ctx).
		Where("business_id = ? AND provider_message_id = ?", businessID, providerMessageID).
		Order("created_at DESC").
		First(&msg).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return convService.GetConversation(ctx, businessID, msg.ConversationID)
}

func findSandboxConversationByPhone(
	ctx context.Context,
	db *gorm.DB,
	convService *conversations.Service,
	businessID uuid.UUID,
	phone string,
) (*conversations.Conversation, error) {
	var row struct {
		ConversationID uuid.UUID
	}
	err := db.WithContext(ctx).
		Table("conversations c").
		Select("c.id AS conversation_id").
		Joins("JOIN customers cust ON cust.id = c.customer_id").
		Where("c.business_id = ? AND c.channel = 'whatsapp' AND cust.phone = ?", businessID, phone).
		Order("c.last_message_at DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.ConversationID == uuid.Nil {
		return nil, nil
	}
	return convService.GetConversation(ctx, businessID, row.ConversationID)
}

const devWhatsAppSandboxHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <meta name="color-scheme" content="light dark" />
  <title>Biztika WhatsApp AI Sandbox</title>
  <style>
    :root {
      --bg-light: #f4f6f8;
      --bg-dark: #0f1419;
      --surface-light: #ffffff;
      --surface-dark: #161d24;
      --border-light: #dce2e8;
      --border-dark: #28333e;
      --text-light: #12181f;
      --text-dark: #eef2f6;
      --muted-light: #5c6b7a;
      --muted-dark: #8fa0b0;
      --brand-light: #0f766e;
      --brand-dark: #2dd4bf;
      --brand-text-light: #ffffff;
      --brand-text-dark: #062825;
      --customer-light: #dcf8c6;
      --customer-dark: #064e3b;
      --assistant-light: #eef2f6;
      --assistant-dark: #1e293b;

      --bg: var(--bg-light);
      --surface: var(--surface-light);
      --border: var(--border-light);
      --text: var(--text-light);
      --muted: var(--muted-light);
      --brand: var(--brand-light);
      --brand-text: var(--brand-text-light);
      --bubble-customer: var(--customer-light);
      --bubble-assistant: var(--assistant-light);
      color-scheme: light dark;
      accent-color: var(--brand);
    }
    @media (prefers-color-scheme: dark) {
      :root {
        --bg: var(--bg-dark);
        --surface: var(--surface-dark);
        --border: var(--border-dark);
        --text: var(--text-dark);
        --muted: var(--muted-dark);
        --brand: var(--brand-dark);
        --brand-text: var(--brand-text-dark);
        --bubble-customer: var(--customer-dark);
        --bubble-assistant: var(--assistant-dark);
      }
    }
    @supports (color: light-dark(white, black)) {
      :root {
        --bg: light-dark(var(--bg-light), var(--bg-dark));
        --surface: light-dark(var(--surface-light), var(--surface-dark));
        --border: light-dark(var(--border-light), var(--border-dark));
        --text: light-dark(var(--text-light), var(--text-dark));
        --muted: light-dark(var(--muted-light), var(--muted-dark));
        --brand: light-dark(var(--brand-light), var(--brand-dark));
        --brand-text: light-dark(var(--brand-text-light), var(--brand-text-dark));
        --bubble-customer: light-dark(var(--customer-light), var(--customer-dark));
        --bubble-assistant: light-dark(var(--assistant-light), var(--assistant-dark));
      }
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      background: var(--bg);
      color: var(--text);
      line-height: 1.45;
    }
    .layout {
      max-width: 1100px;
      margin: 0 auto;
      padding: 20px;
      display: grid;
      grid-template-columns: 340px 1fr;
      gap: 16px;
    }
    @media (max-width: 860px) {
      .layout { grid-template-columns: 1fr; }
    }
    .card {
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: 12px;
      padding: 16px;
    }
    h1 { font-size: 18px; margin: 0 0 4px; }
    h2 { font-size: 14px; margin: 0 0 12px; color: var(--muted); font-weight: 600; text-transform: uppercase; letter-spacing: 0.04em; }
    .sub { font-size: 13px; color: var(--muted); margin-bottom: 16px; }
    .field { margin-bottom: 12px; }
    label { display: block; font-size: 12px; font-weight: 600; margin-bottom: 4px; color: var(--muted); }
    input, select, textarea {
      width: 100%;
      padding: 8px 10px;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--bg);
      color: var(--text);
      font: inherit;
      font-size: 14px;
    }
    button {
      border: 0;
      border-radius: 8px;
      padding: 9px 14px;
      font: inherit;
      font-size: 13px;
      font-weight: 600;
      cursor: pointer;
    }
    .btn-primary { background: var(--brand); color: var(--brand-text); }
    .btn-primary:disabled { opacity: 0.6; cursor: wait; }
    .btn-ghost { background: transparent; border: 1px solid var(--border); color: var(--text); }
    .badge {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      font-size: 12px;
      font-weight: 600;
      padding: 4px 8px;
      border-radius: 999px;
      border: 1px solid var(--border);
      margin-bottom: 12px;
    }
    .dot { width: 8px; height: 8px; border-radius: 50%; background: #ef4444; }
    .dot.ok { background: #10b981; }
    .chips { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 10px; }
    .chip { font-size: 12px; padding: 5px 9px; border-radius: 999px; background: var(--bg); border: 1px solid var(--border); color: var(--text); }
    .chat-wrap { display: flex; flex-direction: column; height: 640px; }
    .messages {
      flex: 1;
      overflow-y: auto;
      padding: 8px 4px;
      display: flex;
      flex-direction: column;
      gap: 10px;
    }
    .msg {
      max-width: 78%;
      padding: 10px 12px;
      border-radius: 12px;
      font-size: 14px;
      white-space: pre-wrap;
      word-break: break-word;
    }
    .msg.customer { align-self: flex-end; background: var(--bubble-customer); }
    .msg.assistant, .msg.you, .msg.system { align-self: flex-start; background: var(--bubble-assistant); }
    .msg-meta { font-size: 11px; color: var(--muted); margin-bottom: 4px; font-weight: 600; }
    .product-card {
      margin-top: 6px;
      padding: 8px 10px;
      border-radius: 8px;
      border: 1px solid var(--border);
      background: var(--surface);
      font-size: 13px;
    }
    .chat-form { display: flex; gap: 8px; margin-top: 12px; align-items: flex-end; }
    .chat-form textarea { min-height: 44px; max-height: 120px; resize: vertical; }
    .trace {
      margin-top: 12px;
      font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
      font-size: 12px;
      background: var(--bg);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 10px;
      max-height: 150px;
      overflow: auto;
      white-space: pre-wrap;
    }
    .visually-hidden {
      position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px;
      overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0;
    }
  </style>
</head>
<body>
  <div class="layout">
    <aside class="card">
      <h1>WhatsApp AI Sandbox</h1>
      <p class="sub">Dev-only simulator running the real outbox, store scan, and AI responder.</p>
      <div class="badge" id="ai-badge"><span class="dot" id="ai-dot"></span><span id="ai-status">Checking AI config...</span></div>

      <div class="field">
        <label for="business-select">Business (Store)</label>
        <select id="business-select"></select>
      </div>

      <div class="field">
        <label for="from-input">Simulated Customer Phone</label>
        <input id="from-input" type="text" value="+2348012345678" />
      </div>

      <div class="field">
        <label for="status-select">Conversation Status</label>
        <div style="display:flex; gap:8px;">
          <select id="status-select">
            <option value="assistant">assistant (AI replies)</option>
            <option value="you">you (Human takeover)</option>
            <option value="needs_human">needs_human (Escalated)</option>
            <option value="closed">closed</option>
          </select>
          <button type="button" class="btn-ghost" id="save-status-btn">Set</button>
        </div>
      </div>

      <h2>Quick Prompts</h2>
      <div class="chips">
        <button type="button" class="chip" data-prompt="i need black shirt">i need black shirt</button>
        <button type="button" class="chip" data-prompt="what products do you have?">what products do you have?</button>
        <button type="button" class="chip" data-prompt="how much is your cheapest item?">cheapest item?</button>
        <button type="button" class="chip" data-prompt="I want a refund please">refund (handover)</button>
      </div>

      <h2>Last Execution Trace</h2>
      <pre class="trace" id="trace-box">Send a message to inspect the trace.</pre>
    </aside>

    <main class="card chat-wrap">
      <div class="messages" id="messages"></div>

      <form class="chat-form" id="chat-form">
        <label for="chat-input" class="visually-hidden">Customer WhatsApp message</label>
        <textarea id="chat-input" placeholder="Type a simulated customer WhatsApp message..."></textarea>
        <button type="submit" class="btn-primary" id="send-button">Send</button>
      </form>
    </main>
  </div>

  <script>
    const businessSelect = document.getElementById('business-select');
    const fromInput = document.getElementById('from-input');
    const statusSelect = document.getElementById('status-select');
    const saveStatusBtn = document.getElementById('save-status-btn');
    const messagesEl = document.getElementById('messages');
    const traceBox = document.getElementById('trace-box');
    const form = document.getElementById('chat-form');
    const textarea = document.getElementById('chat-input');
    const sendBtn = document.getElementById('send-button');
    const aiDot = document.getElementById('ai-dot');
    const aiStatus = document.getElementById('ai-status');

    let currentConversationId = '';

    async function loadMeta() {
      const res = await fetch('/dev/whatsapp/sandbox/businesses');
      const data = await res.json();
      if (data.ai_available) {
        aiDot.classList.add('ok');
        aiStatus.textContent = 'AI Ready: ' + (data.ai_provider || 'configured') + (data.ai_model ? ' (' + data.ai_model + ')' : '');
      } else {
        aiDot.classList.remove('ok');
        aiStatus.textContent = 'AI Disabled (set GEMINI_API_KEY in backend/.env)';
      }

      businessSelect.replaceChildren();
      const businesses = data.businesses || [];
      if (businesses.length === 0) {
        const opt = document.createElement('option');
        opt.value = '';
        opt.textContent = 'No active businesses found';
        businessSelect.appendChild(opt);
        return;
      }
      for (const b of businesses) {
        const opt = document.createElement('option');
        opt.value = b.id;
        opt.textContent = b.name + ' (' + b.active_products + ' active products)';
        businessSelect.appendChild(opt);
      }
      await loadConversation();
    }

    async function loadConversation() {
      const businessId = businessSelect.value;
      const from = fromInput.value.trim();
      if (!businessId || !from) return;
      const res = await fetch('/dev/whatsapp/sandbox/conversation?business_id=' + encodeURIComponent(businessId) + '&from=' + encodeURIComponent(from));
      if (!res.ok) return;
      const data = await res.json();
      renderConversation(data.conversation);
    }

    function renderConversation(conv) {
      messagesEl.replaceChildren();
      if (!conv) {
        currentConversationId = '';
        const empty = document.createElement('div');
        empty.className = 'sub';
        empty.textContent = 'No messages yet for this customer. Send one below to start.';
        messagesEl.appendChild(empty);
        return;
      }
      currentConversationId = conv.id || '';
      if (conv.status) {
        statusSelect.value = conv.status;
      }
      const list = conv.messages || [];
      for (const m of list) {
        const box = document.createElement('div');
        box.className = 'msg ' + (m.sender_role || 'customer');

        const meta = document.createElement('div');
        meta.className = 'msg-meta';
        meta.textContent = (m.sender_role || 'unknown').toUpperCase() + ' • ' + (m.message_type || 'TEXT');
        box.appendChild(meta);

        const body = document.createElement('div');
        body.textContent = m.text || '';
        box.appendChild(body);

        if (m.message_type === 'PRODUCT' && m.metadata) {
          const card = document.createElement('div');
          card.className = 'product-card';
          const priceMinor = Number(m.metadata.price_minor || 0);
          const currency = m.metadata.currency || 'NGN';
          card.textContent = (m.metadata.title || 'Product') + ' — ' + currency + ' ' + (priceMinor / 100).toFixed(2) + (m.metadata.url ? '\n' + m.metadata.url : '');
          box.appendChild(card);
        }
        messagesEl.appendChild(box);
      }
      messagesEl.scrollTop = messagesEl.scrollHeight;
    }

    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      const businessId = businessSelect.value;
      const from = fromInput.value.trim();
      const text = textarea.value.trim();
      if (!businessId || !from || !text) return;

      sendBtn.disabled = true;
      traceBox.textContent = 'Running pipeline (save -> outbox -> store scan -> AI)...';
      try {
        const res = await fetch('/dev/whatsapp/sandbox', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ business_id: businessId, from, text }),
        });
        const data = await res.json();
        if (!res.ok) {
          traceBox.textContent = 'Error (' + res.status + '): ' + JSON.stringify(data, null, 2);
          return;
        }
        textarea.value = '';
        renderConversation(data.conversation);
        traceBox.textContent = JSON.stringify({
          duration_ms: data.duration_ms,
          processed_events: data.processed_events,
          ai_available: data.ai_available,
          ai_provider: data.ai_provider,
          ai_model: data.ai_model,
          provider_message_id: data.provider_message_id,
          conversation_id: data.conversation ? data.conversation.id : null,
          conversation_status: data.conversation ? data.conversation.status : null,
          handover_reason: data.conversation ? data.conversation.handover_reason : null,
        }, null, 2);
      } finally {
        sendBtn.disabled = false;
      }
    });

    textarea.addEventListener('keydown', (event) => {
      if (event.key === 'Enter' && !event.shiftKey) {
        event.preventDefault();
        if (event.isComposing || event.keyCode === 229) {
          return;
        }
        form.requestSubmit();
      }
    });

    saveStatusBtn.addEventListener('click', async () => {
      if (!currentConversationId || !businessSelect.value) return;
      const res = await fetch('/dev/whatsapp/sandbox/status', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          business_id: businessSelect.value,
          conversation_id: currentConversationId,
          status: statusSelect.value,
        }),
      });
      const data = await res.json();
      traceBox.textContent = 'Status updated: ' + JSON.stringify(data.conversation ? { id: data.conversation.id, status: data.conversation.status } : data, null, 2);
    });

    for (const chip of document.querySelectorAll('.chip')) {
      chip.addEventListener('click', () => {
        textarea.value = chip.dataset.prompt || '';
        textarea.focus();
      });
    }

    businessSelect.addEventListener('change', loadConversation);
    fromInput.addEventListener('change', loadConversation);
    loadMeta();
  </script>
</body>
</html>`
