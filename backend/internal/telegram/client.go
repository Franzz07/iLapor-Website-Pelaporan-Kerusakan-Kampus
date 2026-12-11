package telegram

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL = "https://api.telegram.org"
	maxAPIRespBytes   = 2 * 1024 * 1024
)

// Telegram Bot API models (subset required by Phase 5 Long Polling & technician workflow).
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message,omitempty"`
	CallbackQuery *CallbackQuery `json:"callback_query,omitempty"`
}

type Message struct {
	MessageID  int64       `json:"message_id"`
	From       *User       `json:"from,omitempty"`
	SenderChat *Chat       `json:"sender_chat,omitempty"`
	Chat       Chat        `json:"chat"`
	Text       string      `json:"text,omitempty"`
	Caption    string      `json:"caption,omitempty"`
	Photo      []PhotoSize `json:"photo,omitempty"`
	Document   *Document   `json:"document,omitempty"`
	Video      *Video      `json:"video,omitempty"`
}

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

type Chat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"` // private, group, supergroup, channel
	Title string `json:"title,omitempty"`
}

type PhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int64  `json:"file_size,omitempty"`
}

type Document struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
}

type Video struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message,omitempty"`
	Data    string   `json:"data,omitempty"`
}

type ChatMember struct {
	Status string `json:"status"` // creator, administrator, member, restricted, left, kicked
	User   *User  `json:"user,omitempty"`
}

type InlineKeyboardMarkup struct {
	InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
}

type InlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type FileInfo struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size,omitempty"`
	FilePath string `json:"file_path,omitempty"`
}

type SendMessageRequest struct {
	ChatID                int64                 `json:"chat_id"`
	Text                  string                `json:"text"`
	ReplyToMessageID      int64                 `json:"reply_to_message_id,omitempty"`
	DisableWebPagePreview bool                  `json:"disable_web_page_preview,omitempty"`
	ReplyMarkup           *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

type SendPhotoRequest struct {
	ChatID      int64
	Caption     string
	Filename    string
	MimeType    string
	PhotoData   []byte
	ReplyMarkup *InlineKeyboardMarkup
}

type EditMessageTextRequest struct {
	ChatID                int64                 `json:"chat_id"`
	MessageID             int64                 `json:"message_id"`
	Text                  string                `json:"text"`
	DisableWebPagePreview bool                  `json:"disable_web_page_preview,omitempty"`
	ReplyMarkup           *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

type EditMessageCaptionRequest struct {
	ChatID      int64                 `json:"chat_id"`
	MessageID   int64                 `json:"message_id"`
	Caption     string                `json:"caption"`
	ReplyMarkup *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

// APIError represents an error returned by the Telegram Bot API with retry metadata.
type APIError struct {
	Method      string
	StatusCode  int
	ErrorCode   int
	Description string
	RetryAfter  time.Duration
	Permanent   bool
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram %s failed (http=%d code=%d): %s", e.Method, e.StatusCode, e.ErrorCode, e.Description)
}

// IsNotModified reports whether Telegram rejected an edit because the message content is unchanged.
func (e *APIError) IsNotModified() bool {
	return e != nil && e.ErrorCode == 400 && strings.Contains(strings.ToLower(e.Description), "message is not modified")
}

// BotAPI defines the Telegram Bot API methods used by the poller, handler, and outbox sender.
type BotAPI interface {
	GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]Update, error)
	SendMessage(ctx context.Context, req SendMessageRequest) (Message, error)
	SendPhoto(ctx context.Context, req SendPhotoRequest) (Message, error)
	EditMessageText(ctx context.Context, req EditMessageTextRequest) error
	EditMessageCaption(ctx context.Context, req EditMessageCaptionRequest) error
	EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int64, markup *InlineKeyboardMarkup) error
	AnswerCallbackQuery(ctx context.Context, callbackID string, text string, showAlert bool) error
	GetChatMember(ctx context.Context, chatID int64, userID int64) (ChatMember, error)
	GetFile(ctx context.Context, fileID string) (FileInfo, error)
	DownloadFile(ctx context.Context, filePath string, maxBytes int64) (io.ReadCloser, error)
}

// Client is a thin stdlib HTTP client for the official Telegram Bot API.
// All returned errors scrub the bot token so credentials never leak into logs or database columns.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// ClientOption configures optional Client settings (such as BaseURL for mock HTTP tests).
type ClientOption func(*Client)

// WithBaseURL overrides the Telegram API base URL (used in unit tests with httptest.Server).
func WithBaseURL(baseURL string) ClientOption {
	return func(c *Client) {
		trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if trimmed != "" {
			c.baseURL = trimmed
		}
	}
}

// WithHTTPClient overrides the underlying HTTP client.
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// DefaultHTTPClient builds an HTTP/1.1 client tuned for Telegram Bot API calls.
// Disabling HTTP/2 avoids large multipart sendPhoto flow-control stalls under Docker/WSL2 NAT
// while keeping long-polling and file uploads reliable over IPv4/IPv6.
func DefaultHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          make(map[string]func(string, *tls.Conn) http.RoundTripper),
		MaxIdleConns:          10,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
}

// NewClient creates a Telegram Bot API HTTP client.
func NewClient(token string, opts ...ClientOption) *Client {
	c := &Client{
		baseURL:    defaultAPIBaseURL,
		token:      strings.TrimSpace(token),
		httpClient: DefaultHTTPClient(60 * time.Second),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

type apiEnvelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters,omitempty"`
}

func (c *Client) methodURL(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.token, method)
}

func (c *Client) fileURL(filePath string) string {
	cleaned := strings.TrimLeft(strings.TrimSpace(filePath), "/")
	return fmt.Sprintf("%s/file/bot%s/%s", c.baseURL, c.token, cleaned)
}

// ScrubSecret strips the configured bot token and any /bot<id>:<secret> URL segments from s.
func (c *Client) ScrubSecret(s string) string {
	out := s
	if c != nil && c.token != "" {
		out = strings.ReplaceAll(out, c.token, "[REDACTED]")
	}
	return ScrubBotTokenURL(out)
}

// ScrubBotTokenURL replaces any /bot<digits>:<secret> path segment with /bot[REDACTED].
func ScrubBotTokenURL(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if i+4 <= len(s) && strings.EqualFold(s[i:i+4], "/bot") {
			j := i + 4
			digits := 0
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				digits++
				j++
			}
			if digits >= 5 && j < len(s) && s[j] == ':' {
				k := j + 1
				for k < len(s) && s[k] != '/' && s[k] != ' ' && s[k] != '"' && s[k] != '\'' && s[k] != '?' {
					k++
				}
				b.WriteString("/bot[REDACTED]")
				i = k
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func (c *Client) sanitizeErr(method string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("telegram %s timeout: %w", method, context.DeadlineExceeded)
	}
	return fmt.Errorf("telegram %s request failed: %s", method, c.ScrubSecret(err.Error()))
}

func (c *Client) callJSON(ctx context.Context, method string, payload any, out any) error {
	if c.token == "" {
		return &APIError{
			Method:      method,
			StatusCode:  0,
			Description: "telegram bot token is not configured",
			Permanent:   true,
		}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal telegram %s request: %w", method, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.methodURL(method), bytes.NewReader(bodyBytes))
	if err != nil {
		return c.sanitizeErr(method, err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return c.sanitizeErr(method, err)
	}
	defer resp.Body.Close()

	return c.decodeEnvelope(method, resp, out)
}

func (c *Client) decodeEnvelope(method string, resp *http.Response, out any) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIRespBytes))
	if err != nil {
		return c.sanitizeErr(method, err)
	}

	var env apiEnvelope
	if jsonErr := json.Unmarshal(raw, &env); jsonErr != nil {
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			return &APIError{
				Method:      method,
				StatusCode:  resp.StatusCode,
				Description: "invalid upstream response body",
				Permanent:   false,
			}
		}
		return &APIError{
			Method:      method,
			StatusCode:  resp.StatusCode,
			Description: "invalid JSON response from telegram API",
			Permanent:   resp.StatusCode >= 400 && resp.StatusCode < 500,
		}
	}

	if !env.OK || resp.StatusCode >= 400 {
		var retryAfter time.Duration
		if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
			retryAfter = time.Duration(env.Parameters.RetryAfter) * time.Second
		} else if hdr := strings.TrimSpace(resp.Header.Get("Retry-After")); hdr != "" {
			if sec, convErr := strconv.Atoi(hdr); convErr == nil && sec > 0 {
				retryAfter = time.Duration(sec) * time.Second
			}
		}
		code := env.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		permanent := code >= 400 && code < 500 && code != http.StatusTooManyRequests && code != http.StatusRequestTimeout
		return &APIError{
			Method:      method,
			StatusCode:  resp.StatusCode,
			ErrorCode:   code,
			Description: c.ScrubSecret(strings.TrimSpace(env.Description)),
			RetryAfter:  retryAfter,
			Permanent:   permanent,
		}
	}

	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("decode telegram %s result: %w", method, err)
		}
	}
	return nil
}

func (c *Client) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]Update, error) {
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	payload := map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"allowed_updates": []string{"message", "callback_query"},
	}
	var updates []Update
	if err := c.callJSON(ctx, "getUpdates", payload, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

func (c *Client) SendMessage(ctx context.Context, req SendMessageRequest) (Message, error) {
	var msg Message
	if err := c.callJSON(ctx, "sendMessage", req, &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func (c *Client) SendPhoto(ctx context.Context, req SendPhotoRequest) (Message, error) {
	if c.token == "" {
		return Message{}, &APIError{
			Method:      "sendPhoto",
			Description: "telegram bot token is not configured",
			Permanent:   true,
		}
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	_ = mw.WriteField("chat_id", strconv.FormatInt(req.ChatID, 10))
	if req.Caption != "" {
		_ = mw.WriteField("caption", req.Caption)
	}
	if req.ReplyMarkup != nil {
		b, err := json.Marshal(req.ReplyMarkup)
		if err != nil {
			return Message{}, fmt.Errorf("marshal sendPhoto reply_markup: %w", err)
		}
		_ = mw.WriteField("reply_markup", string(b))
	}

	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = "photo.jpg"
	}
	mimeType := strings.TrimSpace(req.MimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="photo"; filename="%s"`, filename))
	partHeader.Set("Content-Type", mimeType)
	pw, err := mw.CreatePart(partHeader)
	if err != nil {
		return Message{}, fmt.Errorf("create photo multipart part: %w", err)
	}
	if _, err := pw.Write(req.PhotoData); err != nil {
		return Message{}, fmt.Errorf("write photo multipart bytes: %w", err)
	}
	if err := mw.Close(); err != nil {
		return Message{}, fmt.Errorf("close photo multipart writer: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.methodURL("sendPhoto"), &body)
	if err != nil {
		return Message{}, c.sanitizeErr("sendPhoto", err)
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return Message{}, c.sanitizeErr("sendPhoto", err)
	}
	defer resp.Body.Close()

	var msg Message
	if err := c.decodeEnvelope("sendPhoto", resp, &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func (c *Client) EditMessageText(ctx context.Context, req EditMessageTextRequest) error {
	return c.callJSON(ctx, "editMessageText", req, nil)
}

func (c *Client) EditMessageCaption(ctx context.Context, req EditMessageCaptionRequest) error {
	return c.callJSON(ctx, "editMessageCaption", req, nil)
}

func (c *Client) EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int64, markup *InlineKeyboardMarkup) error {
	payload := map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	}
	if markup != nil {
		payload["reply_markup"] = markup
	} else {
		payload["reply_markup"] = InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{}}
	}
	return c.callJSON(ctx, "editMessageReplyMarkup", payload, nil)
}

func (c *Client) AnswerCallbackQuery(ctx context.Context, callbackID string, text string, showAlert bool) error {
	payload := map[string]any{
		"callback_query_id": callbackID,
		"show_alert":        showAlert,
	}
	if strings.TrimSpace(text) != "" {
		msg := strings.TrimSpace(text)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		payload["text"] = msg
	}
	return c.callJSON(ctx, "answerCallbackQuery", payload, nil)
}

func (c *Client) GetChatMember(ctx context.Context, chatID int64, userID int64) (ChatMember, error) {
	var member ChatMember
	err := c.callJSON(ctx, "getChatMember", map[string]any{
		"chat_id": chatID,
		"user_id": userID,
	}, &member)
	if err != nil {
		return ChatMember{}, err
	}
	return member, nil
}

func (c *Client) GetFile(ctx context.Context, fileID string) (FileInfo, error) {
	var info FileInfo
	err := c.callJSON(ctx, "getFile", map[string]any{
		"file_id": strings.TrimSpace(fileID),
	}, &info)
	if err != nil {
		return FileInfo{}, err
	}
	return info, nil
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

// DownloadFile streams a Telegram file with a strict upper bound (maxBytes+1 so callers can detect overflow).
func (c *Client) DownloadFile(ctx context.Context, filePath string, maxBytes int64) (io.ReadCloser, error) {
	if c.token == "" {
		return nil, &APIError{Method: "downloadFile", Description: "telegram bot token is not configured", Permanent: true}
	}
	if strings.TrimSpace(filePath) == "" {
		return nil, errors.New("telegram file_path is empty")
	}
	if maxBytes <= 0 {
		maxBytes = 5 * 1024 * 1024
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.fileURL(filePath), nil)
	if err != nil {
		return nil, c.sanitizeErr("downloadFile", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.sanitizeErr("downloadFile", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, &APIError{
			Method:      "downloadFile",
			StatusCode:  resp.StatusCode,
			ErrorCode:   resp.StatusCode,
			Description: fmt.Sprintf("unexpected HTTP status %d while downloading file", resp.StatusCode),
			Permanent:   resp.StatusCode >= 400 && resp.StatusCode < 500,
		}
	}
	if resp.ContentLength > maxBytes {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("telegram file exceeds maximum allowed size (%d bytes)", maxBytes)
	}
	return limitedReadCloser{
		Reader: io.LimitReader(resp.Body, maxBytes+1),
		Closer: resp.Body,
	}, nil
}
