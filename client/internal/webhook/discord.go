package webhook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type DiscordWebhook struct {
	Content string         `json:"content,omitempty"`
	Embeds  []DiscordEmbed `json:"embeds,omitempty"`
}

type DiscordEmbed struct {
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	URL         string            `json:"url,omitempty"`
	Color       int               `json:"color,omitempty"`
	Timestamp   string            `json:"timestamp,omitempty"`
	Footer      *DiscordFooter    `json:"footer,omitempty"`
	Thumbnail   *DiscordThumbnail `json:"thumbnail,omitempty"`
	Fields      []DiscordField    `json:"fields,omitempty"`
}

type DiscordThumbnail struct {
	URL string `json:"url"`
}

type DiscordFooter struct {
	Text string `json:"text"`
}

type DiscordField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

// Sender handles sending Discord webhooks
type Sender struct {
	webhookURL string
	client     *http.Client
}

// NewSender creates a new Discord webhook sender
func NewSender(webhookURL string) *Sender {
	return &Sender{
		webhookURL: webhookURL,
		client:     &http.Client{Timeout: 10 * time.Second},
	}
}

func shikariEmbed(title, productName, sku string, color int, imageURL string, fields []DiscordField) DiscordEmbed {
	e := DiscordEmbed{
		Title:       title,
		Description: fmt.Sprintf("[%s](https://www.target.com/p/-/A-%s)", productName, sku),
		Color:       color,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		Footer:      &DiscordFooter{Text: "Eclipse Beta"},
		Fields:      fields,
	}
	if imageURL != "" {
		e.Thumbnail = &DiscordThumbnail{URL: imageURL}
	}
	return e
}

func standardFields(profileName, orderID string, quantity int, accountEmail, proxyIP string) []DiscordField {
	orderVal := orderID
	if orderVal == "" {
		orderVal = "—"
	}
	proxyVal := proxyIP
	if proxyVal == "" {
		proxyVal = "localhost"
	}
	return []DiscordField{
		{Name: "Site", Value: "Target", Inline: true},
		{Name: "Profile", Value: "||" + profileName + "||", Inline: true},
		{Name: "Order ID", Value: "||" + orderVal + "||", Inline: true},
		{Name: "Quantity", Value: fmt.Sprintf("%d", quantity), Inline: true},
		{Name: "Account", Value: "||" + accountEmail + "||", Inline: true},
		{Name: "Proxy", Value: "||" + proxyVal + "||", Inline: true},
	}
}

// cancelTitle extracts a readable label from "CANCEL_FRAUD | Technical issue | Policy - Item Demand".
func cancelTitle(reason string) string {
	const prefix = "Policy - "
	parts := strings.Split(reason, "|")
	for i := len(parts) - 1; i >= 0; i-- {
		part := strings.TrimSpace(parts[i])
		if strings.HasPrefix(part, prefix) {
			return part[len(prefix):]
		}
	}
	if len(parts) > 0 {
		return strings.TrimSpace(parts[len(parts)-1])
	}
	return reason
}

// SendATCFailure sends a webhook for failed add to cart.
func (s *Sender) SendATCFailure(accountEmail, sku, productName, reason string, quantity int, browser string) error {
	fields := []DiscordField{
		{Name: "Account", Value: accountEmail, Inline: true},
		{Name: "SKU", Value: sku, Inline: true},
		{Name: "Quantity", Value: fmt.Sprintf("%d", quantity), Inline: true},
	}
	if browser != "" {
		fields = append(fields, DiscordField{Name: "Browser", Value: browser, Inline: true})
	}
	fields = append(fields, DiscordField{Name: "Reason", Value: fmt.Sprintf("```%s```", reason), Inline: false})
	return s.send(DiscordWebhook{
		Embeds: []DiscordEmbed{{
			Title:     "❌ Add to Cart — Failed",
			Color:     0xED4245,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Footer:    &DiscordFooter{Text: "Eclipse"},
			Fields:    fields,
		}},
	})
}

// SendCheckoutSuccess sends a Shikari-style green embed for a confirmed order.
func (s *Sender) SendCheckoutSuccess(accountEmail, sku, productName, orderID string, quantity int, profileName, imageURL, proxyIP, total string) error {
	fields := standardFields(profileName, orderID, quantity, accountEmail, proxyIP)
	if total != "" && total != "N/A" {
		fields = append(fields, DiscordField{Name: "Total", Value: total, Inline: false})
	}
	embed := shikariEmbed("Successful Checkout!", productName, sku, 0x57F287, imageURL, fields)
	return s.send(DiscordWebhook{Embeds: []DiscordEmbed{embed}})
}

// SendCheckoutFailure sends a Shikari-style embed for a failed or auto-cancelled checkout.
func (s *Sender) SendCheckoutFailure(accountEmail, sku, productName, step, reason string, quantity int, profileName, imageURL, proxyIP string) error {
	var title string
	var color int
	if step == "Cancelled" {
		title = "Order Canceled: " + cancelTitle(reason)
		color = 0xFEE75C
	} else {
		title = "Checkout Failed: " + step
		color = 0xED4245
	}
	fields := standardFields(profileName, "", quantity, accountEmail, proxyIP)
	embed := shikariEmbed(title, productName, sku, color, imageURL, fields)
	return s.send(DiscordWebhook{Embeds: []DiscordEmbed{embed}})
}

// SendOrderCancelled sends a Shikari-style embed for a test_and_cancel success.
func (s *Sender) SendOrderCancelled(accountEmail, orderID, sku, productName string, quantity int, profileName, imageURL, proxyIP string) error {
	fields := standardFields(profileName, orderID, quantity, accountEmail, proxyIP)
	embed := shikariEmbed("Order Canceled: Test & Cancel", productName, sku, 0x5865F2, imageURL, fields)
	return s.send(DiscordWebhook{Embeds: []DiscordEmbed{embed}})
}

// SendAddressChangeSuccess sends a webhook when a post-order address redirect succeeds.
func (s *Sender) SendAddressChangeSuccess(accountEmail, orderID, masterProfileName, newAddress string) error {
	fields := []DiscordField{
		{Name: "Account", Value: accountEmail, Inline: true},
		{Name: "Order ID", Value: orderID, Inline: true},
	}
	if masterProfileName != "" {
		fields = append(fields, DiscordField{Name: "Redirect Profile", Value: masterProfileName, Inline: true})
	}
	if newAddress != "" {
		fields = append(fields, DiscordField{Name: "New Address", Value: newAddress, Inline: false})
	}
	return s.send(DiscordWebhook{
		Embeds: []DiscordEmbed{{
			Title:     "✅ Address Redirect — Success",
			Color:     0x57F287,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Footer:    &DiscordFooter{Text: "Eclipse"},
			Fields:    fields,
		}},
	})
}

// SendAddressChangeFailed sends a webhook when a post-order address redirect fails.
func (s *Sender) SendAddressChangeFailed(accountEmail, orderID, masterProfileName, reason string) error {
	fields := []DiscordField{
		{Name: "Account", Value: accountEmail, Inline: true},
		{Name: "Order ID", Value: orderID, Inline: true},
	}
	if masterProfileName != "" {
		fields = append(fields, DiscordField{Name: "Redirect Profile", Value: masterProfileName, Inline: true})
	}
	fields = append(fields, DiscordField{Name: "Reason", Value: fmt.Sprintf("```%s```", reason), Inline: false})
	return s.send(DiscordWebhook{
		Embeds: []DiscordEmbed{{
			Title:     "❌ Address Redirect — Failed",
			Color:     0xED4245,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Footer:    &DiscordFooter{Text: "Eclipse"},
			Fields:    fields,
		}},
	})
}

// SendTestWebhook sends a test webhook to verify configuration.
func (s *Sender) SendTestWebhook() error {
	return s.send(DiscordWebhook{
		Embeds: []DiscordEmbed{{
			Title:       "✅ Webhook Test",
			Description: "Eclipse webhook configured successfully!",
			Color:       0x57F287,
			Timestamp:   time.Now().UTC().Format(time.RFC3339),
			Footer:      &DiscordFooter{Text: "Eclipse Beta"},
		}},
	})
}

func (s *Sender) send(webhook DiscordWebhook) error {
	if s.webhookURL == "" {
		return fmt.Errorf("webhook URL not configured")
	}
	data, err := json.Marshal(webhook)
	if err != nil {
		return fmt.Errorf("failed to marshal webhook: %w", err)
	}
	resp, err := s.client.Post(s.webhookURL, "application/json", bytes.NewBuffer(data))
	if err != nil {
		return fmt.Errorf("failed to send webhook: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}
