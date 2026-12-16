package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
)

type Message struct {
	Event     string    `json:"event"` // organize_ok | organize_fail | wash_upgrade | audit_done | test
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Number    string    `json:"number,omitempty"`
	PosterURL string    `json:"poster_url,omitempty"`
	Time      time.Time `json:"time"`
}

// Dispatcher sends notifications across Telegram, Feishu, WeCom, Bark, and generic Webhook,
// supporting per-channel immediate vs batch-summary toggle.
type Dispatcher struct {
	getSettings func() *config.RuntimeSettings
	onLog       func(level, msg string)

	mu     sync.Mutex
	queues map[string][]Message
	timers map[string]*time.Timer
	stop   bool
}

func NewDispatcher(getSettings func() *config.RuntimeSettings, onLog func(level, msg string)) *Dispatcher {
	return &Dispatcher{
		getSettings: getSettings,
		onLog:       onLog,
		queues:      make(map[string][]Message),
		timers:      make(map[string]*time.Timer),
	}
}

func (d *Dispatcher) Stop() {
	d.mu.Lock()
	d.stop = true
	for _, t := range d.timers {
		t.Stop()
	}
	d.mu.Unlock()
}

func (d *Dispatcher) Publish(msg Message) {
	if msg.Time.IsZero() {
		msg.Time = time.Now()
	}
	rt := d.getSettings()
	for _, ch := range rt.NotifyChannels {
		if !ch.Enabled {
			continue
		}
		if !ch.BatchMode {
			chCopy := ch
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := d.SendChannel(ctx, chCopy, msg); err != nil && d.onLog != nil {
					d.onLog("warn", fmt.Sprintf("notify %s(%s) failed: %v", chCopy.Name, chCopy.Type, err))
				}
			}()
		} else {
			d.enqueueBatch(ch, msg)
		}
	}
}

func (d *Dispatcher) enqueueBatch(ch config.NotifyChannel, msg Message) {
	key := ch.ID
	if key == "" {
		key = ch.Type + ":" + ch.Name
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop {
		return
	}
	d.queues[key] = append(d.queues[key], msg)
	if len(d.queues[key]) >= 20 {
		if t, ok := d.timers[key]; ok {
			t.Stop()
			delete(d.timers, key)
		}
		items := d.queues[key]
		delete(d.queues, key)
		go d.flushBatch(ch, items)
		return
	}
	if _, ok := d.timers[key]; !ok {
		chCopy := ch
		d.timers[key] = time.AfterFunc(20*time.Second, func() {
			d.mu.Lock()
			items := d.queues[key]
			delete(d.queues, key)
			delete(d.timers, key)
			d.mu.Unlock()
			if len(items) > 0 {
				d.flushBatch(chCopy, items)
			}
		})
	}
}

func (d *Dispatcher) flushBatch(ch config.NotifyChannel, items []Message) {
	var okCnt, failCnt int
	var lines []string
	for _, it := range items {
		if strings.Contains(it.Event, "fail") {
			failCnt++
		} else {
			okCnt++
		}
		if len(lines) < 12 {
			lines = append(lines, "• "+it.Title)
		}
	}
	if len(items) > 12 {
		lines = append(lines, fmt.Sprintf("… 等共 %d 条记录", len(items)))
	}
	summary := Message{
		Event: "batch_summary",
		Title: fmt.Sprintf("mtt 批量汇总：成功 %d / 失败 %d", okCnt, failCnt),
		Body:  strings.Join(lines, "\n"),
		Time:  time.Now(),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := d.SendChannel(ctx, ch, summary); err != nil && d.onLog != nil {
		d.onLog("warn", fmt.Sprintf("notify batch %s failed: %v", ch.Name, err))
	}
}

func (d *Dispatcher) SendChannel(ctx context.Context, ch config.NotifyChannel, msg Message) error {
	rt := d.getSettings()
	hc := config.NewHTTPClient(rt.ProxyURL, 15*time.Second)

	switch strings.ToLower(strings.TrimSpace(ch.Type)) {
	case "telegram":
		if ch.Token == "" || ch.ChatID == "" {
			return errors.New("telegram requires token and chat_id")
		}
		apiBase := strings.TrimRight(strings.TrimSpace(ch.Endpoint), "/")
		if apiBase == "" {
			apiBase = "https://api.telegram.org"
		}
		text := fmt.Sprintf("*%s*\n%s", escapeTG(msg.Title), escapeTG(msg.Body))
		payload := map[string]any{
			"chat_id":    ch.ChatID,
			"text":       text,
			"parse_mode": "Markdown",
		}
		return postJSON(ctx, hc, fmt.Sprintf("%s/bot%s/sendMessage", apiBase, ch.Token), payload)

	case "feishu":
		if ch.Endpoint == "" {
			return errors.New("feishu requires webhook endpoint")
		}
		payload := map[string]any{
			"msg_type": "text",
			"content": map[string]any{
				"text": msg.Title + "\n" + msg.Body,
			},
		}
		return postJSON(ctx, hc, ch.Endpoint, payload)

	case "wecom":
		if ch.Endpoint == "" {
			return errors.New("wecom requires webhook endpoint")
		}
		payload := map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"content": fmt.Sprintf("**%s**\n%s", msg.Title, msg.Body),
			},
		}
		return postJSON(ctx, hc, ch.Endpoint, payload)

	case "bark":
		if ch.Endpoint == "" {
			return errors.New("bark requires endpoint")
		}
		base := strings.TrimRight(ch.Endpoint, "/")
		payload := map[string]any{
			"title": msg.Title,
			"body":  msg.Body,
			"group": "mtt",
		}
		if strings.HasSuffix(base, "/push") {
			return postJSON(ctx, hc, base, payload)
		}
		u := fmt.Sprintf("%s/%s/%s", base, url.PathEscape(msg.Title), url.PathEscape(msg.Body))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return fmt.Errorf("bark HTTP %d", resp.StatusCode)
		}
		return nil

	case "webhook":
		if ch.Endpoint == "" {
			return errors.New("webhook requires endpoint")
		}
		return postJSON(ctx, hc, ch.Endpoint, msg)

	default:
		return fmt.Errorf("unsupported notify channel type: %s", ch.Type)
	}
}

func postJSON(ctx context.Context, hc *http.Client, endpoint string, body any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func escapeTG(s string) string {
	s = strings.ReplaceAll(s, "_", "\\_")
	s = strings.ReplaceAll(s, "*", "\\*")
	return s
}
