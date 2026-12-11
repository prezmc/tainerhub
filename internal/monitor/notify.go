package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/prezmc/tainerhub/internal/store"
)

// Message events.
const (
	EventProblem  = "problem"
	EventRecovery = "recovery"
	EventInfo     = "info"
	EventTest     = "test"
)

// Message is one alert, as sent to every channel.
type Message struct {
	Event      string    `json:"event"`
	Level      string    `json:"severity,omitempty"` // info, warning, error or critical; none for a test
	Title      string    `json:"title"`
	Body       string    `json:"message"`
	Rule       string    `json:"rule,omitempty"`
	Host       string    `json:"host,omitempty"`
	Target     string    `json:"target,omitempty"`
	IncidentID int64     `json:"incidentId,omitempty"`
	At         time.Time `json:"at"`
	Link       string    `json:"url,omitempty"`
}

// Kinds are the channel presets.
var Kinds = []string{"ntfy", "gotify", "discord", "slack", "apprise", "json"}

func validKind(k string) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Channel is a channel ready to send to, with its secrets opened.
type Channel struct {
	ID    string
	Name  string
	Kind  string
	URL   string
	Token string
}

// CheckChannel validates what an admin entered and returns the URL's
// scheme and host, which is shown in place of the URL.
func CheckChannel(kind, rawURL, token string) (target string, err error) {
	if !validKind(kind) {
		return "", errors.New("choose a channel type")
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || len(rawURL) > 2048 || strings.IndexFunc(rawURL, unicode.IsControl) >= 0 || strings.ContainsAny(rawURL, " \t") {
		return "", errors.New("enter the address (an http:// or https:// URL)")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter the address as an http:// or https:// URL")
	}
	if kind == "ntfy" && strings.Trim(u.Path, "/") == "" {
		return "", errors.New("add the topic to the address, for example https://ntfy.sh/my-servers")
	}
	if len(token) > 1024 || strings.IndexFunc(token, unicode.IsControl) >= 0 {
		return "", errors.New("the token is too long or has odd characters")
	}
	if kind == "gotify" && strings.TrimSpace(token) == "" {
		return "", errors.New("enter the Gotify application token")
	}
	return u.Scheme + "://" + u.Host, nil
}

// send queues a message for every channel; callers may hold m.mu.
func (m *Monitor) send(msg Message) {
	if m.Link != nil && msg.Link == "" {
		msg.Link = alertLink(m.Link(), msg.IncidentID)
	}
	if m.queue == nil {
		return
	}
	select {
	case m.queue <- msg:
	default:
		m.Log.Warn("alerts: too many messages waiting; dropped one", "title", msg.Title)
	}
}

// alertLink is where a message's link goes: the alert's own page when
// there is one, so a tap on the notification shows its charts.
func alertLink(base string, id int64) string {
	if base == "" || id == 0 {
		return base
	}
	return strings.TrimRight(base, "/") + "/alerts/" + strconv.FormatInt(id, 10)
}

// deliver sends queued messages until ctx ends.
func (m *Monitor) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			m.drain(context.WithoutCancel(ctx))
			return
		case msg := <-m.queue:
			m.deliverOne(ctx, msg)
		}
	}
}

// drain sends what's still queued when the hub stops, without retries
// and within a few seconds, so a problem found just before a restart (an
// update of the hub) isn't lost: its incident already says it was sent.
func (m *Monitor) drain(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		select {
		case msg := <-m.queue:
			m.deliverOne(ctx, msg)
		default:
			return
		}
	}
}

func (m *Monitor) deliverOne(ctx context.Context, msg Message) {
	cs, err := m.DB.ListChannels(ctx)
	if err != nil {
		m.Log.Warn("alerts: list channels", "err", err)
		return
	}
	var wg sync.WaitGroup
	for _, c := range cs {
		if why := SkipReason(c, msg); why != "" {
			m.delivered(ctx, c, msg, "skipped", why)
			continue
		}
		ch, err := m.OpenChannel(c)
		if err != nil {
			m.Log.Warn("alerts: open channel", "channel", c.Name, "err", err)
			const text = "couldn't read its saved address: save it again"
			_ = m.DB.ChannelSent(ctx, c.ID, m.clock(), text)
			m.delivered(ctx, c, msg, "failed", text)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			// Two retries, for a channel that's restarting or briefly down.
			for try, wait := range []time.Duration{0, 20 * time.Second, 2 * time.Minute} {
				if try > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(wait):
					}
				}
				if err = m.Send(ctx, ch, msg); err == nil {
					break
				}
			}
			text, outcome := "", "sent"
			if err != nil {
				text, outcome = err.Error(), "failed"
				m.Log.Warn("alerts: send", "channel", ch.Name, "err", err)
			}
			_ = m.DB.ChannelSent(context.WithoutCancel(ctx), ch.ID, m.clock(), text)
			m.delivered(ctx, c, msg, outcome, text)
		}()
	}
	wg.Wait()
}

// SkipReason says why a channel doesn't get a message, or "" if it does.
func SkipReason(c store.NotifyChannel, msg Message) string {
	switch {
	case !c.Enabled:
		return "the channel is switched off"
	case msg.Event == EventRecovery && !c.Recoveries:
		return "the channel only gets problems, not recoveries"
	case !Reaches(msg.Level, c.MinLevel):
		min := c.MinLevel
		if !ValidLevel(min) {
			min = LevelWarning
		}
		return "the channel only gets " + min + " and above, and this is " + msg.Level
	}
	return ""
}

// delivered records what became of a message about an incident on a
// channel, for the alert's page.
func (m *Monitor) delivered(ctx context.Context, c store.NotifyChannel, msg Message, outcome, reason string) {
	if msg.IncidentID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	d := store.Delivery{IncidentID: msg.IncidentID, ChannelID: c.ID, ChannelName: c.Name, ChannelKind: c.Kind, Event: msg.Event, At: m.clock(), Outcome: outcome, Reason: clip(reason, 400)}
	if err := m.DB.AddDelivery(ctx, d); err != nil {
		m.Log.Warn("alerts: record delivery", "channel", c.Name, "err", err)
	}
}

// OpenChannel unseals a saved channel's URL and token.
func (m *Monitor) OpenChannel(c store.NotifyChannel) (Channel, error) {
	ch := Channel{ID: c.ID, Name: c.Name, Kind: c.Kind}
	if m.Unseal == nil {
		return ch, errors.New("no key")
	}
	u, err := m.Unseal(c.URL, "channel-url:"+c.ID)
	if err != nil {
		return ch, err
	}
	ch.URL = string(u)
	if len(c.Token) > 0 {
		t, err := m.Unseal(c.Token, "channel-token:"+c.ID)
		if err != nil {
			return ch, err
		}
		ch.Token = string(t)
	}
	return ch, nil
}

func (m *Monitor) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		// A webhook that redirects is set up wrong (http to https, or a
		// moved server): say so instead of posting somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Send posts one message to one channel. Errors say what went wrong
// without repeating the URL (it may hold a secret) or the reply.
func (m *Monitor) Send(ctx context.Context, ch Channel, msg Message) error {
	if msg.At.IsZero() {
		msg.At = m.clock()
	}
	req, err := BuildRequest(ctx, ch, msg)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "TainerHub")
	resp, err := m.client().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL
		}
		return fmt.Errorf("couldn't reach %s: %v", req.URL.Host, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return fmt.Errorf("%s redirected (HTTP %d): use the final address, for example https:// instead of http://", req.URL.Host, resp.StatusCode)
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return fmt.Errorf("%s refused it (HTTP %d): check the token or the address", req.URL.Host, resp.StatusCode)
	}
	return fmt.Errorf("%s answered HTTP %d", req.URL.Host, resp.StatusCode)
}

// BuildRequest makes the HTTP request a channel's service expects.
func BuildRequest(ctx context.Context, ch Channel, msg Message) (*http.Request, error) {
	u, err := url.Parse(ch.URL)
	if err != nil || u.Host == "" {
		return nil, errors.New("the saved address isn't a URL")
	}
	body := msg.Body
	var payload any
	headers := map[string]string{}
	switch ch.Kind {
	case "ntfy":
		// JSON publishing: the topic moves from the path into the body,
		// and titles needn't fit in a header.
		topic := strings.Trim(u.Path, "/")
		u.Path, u.RawPath = "/", ""
		prio, tags := 4, []string{"warning"}
		switch {
		case msg.Event == EventRecovery:
			prio, tags = 3, []string{"white_check_mark"}
		case msg.Event == EventTest || msg.Level == LevelInfo:
			prio, tags = 2, []string{"information_source"}
		case msg.Level == LevelCritical:
			prio, tags = 5, []string{"rotating_light"}
		case msg.Level == LevelWarning:
			prio = 3
		}
		p := map[string]any{"topic": topic, "title": msg.Title, "message": body, "priority": prio, "tags": tags}
		if msg.Link != "" {
			p["click"] = msg.Link
		}
		payload = p
		if ch.Token != "" {
			if user, pass, ok := strings.Cut(ch.Token, ":"); ok {
				req := &http.Request{Header: http.Header{}}
				req.SetBasicAuth(user, pass)
				headers["Authorization"] = req.Header.Get("Authorization")
			} else {
				headers["Authorization"] = "Bearer " + ch.Token
			}
		}
	case "gotify":
		u.Path = strings.TrimRight(u.Path, "/") + "/message"
		prio := 8
		switch {
		case msg.Event == EventRecovery || msg.Event == EventTest || msg.Level == LevelInfo:
			prio = 4
		case msg.Level == LevelCritical:
			prio = 10
		case msg.Level == LevelWarning:
			prio = 6
		}
		if msg.Link != "" {
			body += "\n\n" + msg.Link
		}
		payload = map[string]any{"title": msg.Title, "message": body, "priority": prio}
		headers["X-Gotify-Key"] = ch.Token
	case "discord":
		color := 0xd9822b // error
		switch {
		case msg.Event == EventRecovery:
			color = 0x2e9e5b
		case msg.Event == EventTest || msg.Level == LevelInfo:
			color = 0x3b82c4
		case msg.Level == LevelCritical:
			color = 0xd64545
		case msg.Level == LevelWarning:
			color = 0xd9b02b
		}
		e := map[string]any{"title": clip(discordEscape(msg.Title), 250), "description": clip(discordEscape(body), 4000), "color": color, "timestamp": msg.At.UTC().Format(time.RFC3339)}
		if msg.Link != "" {
			e["url"] = msg.Link
		}
		payload = map[string]any{"username": "TainerHub", "embeds": []any{e}}
	case "slack":
		text := "*" + slackEscape(msg.Title) + "*\n" + slackEscape(body)
		if msg.Link != "" {
			text += "\n<" + msg.Link + "|Open TainerHub>"
		}
		payload = map[string]any{"text": text}
	case "apprise":
		typ := "failure"
		switch {
		case msg.Event == EventRecovery:
			typ = "success"
		case msg.Event == EventTest || msg.Level == LevelInfo:
			typ = "info"
		case msg.Level == LevelWarning:
			typ = "warning"
		}
		if msg.Link != "" {
			body += "\n\n" + msg.Link
		}
		payload = map[string]any{"title": msg.Title, "body": body, "type": typ}
		if ch.Token != "" {
			headers["Authorization"] = "Bearer " + ch.Token
		}
	case "json":
		payload = msg
		if ch.Token != "" {
			headers["Authorization"] = "Bearer " + ch.Token
		}
	default:
		return nil, errors.New("unknown channel type")
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("the saved address isn't a URL")
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

// discordEscape keeps Discord from reading markdown in alert text: a name
// in an alert could otherwise show as a masked link, a heading or a
// mention. Every markdown character gets a backslash, and @ a zero-width
// space after it (Discord has no escape for mentions in embeds).
func discordEscape(s string) string {
	return discordEscaper.Replace(s)
}

var discordEscaper = strings.NewReplacer(
	`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, ">", `\>`,
	"[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`, "#", `\#`, "<", `\<`, ":", `\:`,
	"@", "@\u200b",
)

func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// TestMessage is what "Send test" sends.
func (m *Monitor) TestMessage(by string) Message {
	msg := Message{Event: EventTest, Title: "Test from TainerHub", Body: "Alerts will arrive here. Sent by " + by + ".", At: m.clock()}
	if m.Link != nil {
		msg.Link = m.Link()
	}
	return msg
}
