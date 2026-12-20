package ikuai

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oekit/logx"
)

// webSession manages a cookie-authenticated root /Action/call session against an iKuai router.
// iKuai OS 4.0 exposes Docker and QEMU Virtual Machine modules at root /Action/call and requires
// the sess_key cookie returned by POST /Action/login (Bearer API tokens are only accepted on /api/v4.0/*).
type webSession struct {
	baseURL  string
	username string
	password string
	client   *http.Client

	mu       sync.Mutex
	loggedIn bool
}

func newWebSession(baseURL, username, password string, insecure bool, timeout time.Duration) *webSession {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	jar, _ := cookiejar.New(nil)
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure},
	}
	return &webSession{
		baseURL:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		username: strings.TrimSpace(username),
		password: strings.TrimSpace(password),
		client: &http.Client{
			Timeout:   timeout,
			Jar:       jar,
			Transport: transport,
		},
	}
}

func md5HexLower(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *webSession) loginLocked(ctx context.Context) error {
	if s.username == "" || s.password == "" {
		return fmt.Errorf("router web username/password not configured for /Action/call (Docker / VM)")
	}
	payload := map[string]any{
		"username":          s.username,
		"passwd":            md5HexLower(s.password),
		"pass":              base64.StdEncoding.EncodeToString([]byte("salt_11" + s.password)),
		"remember_password": "",
	}
	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/Action/login", bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json;charset=utf-8")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("ikuai /Action/login transport error: %s", logredact.Redact(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ikuai /Action/login HTTP %d: %s", resp.StatusCode, logredact.Redact(string(raw)))
	}
	var lr struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
	}
	if err := json.Unmarshal(raw, &lr); err != nil {
		return fmt.Errorf("ikuai /Action/login invalid JSON response")
	}
	if lr.Code != 0 {
		return fmt.Errorf("ikuai /Action/login failed (code=%d): %s", lr.Code, logredact.Redact(lr.Msg))
	}
	s.loggedIn = true
	return nil
}

// Call invokes POST /Action/call with func_name/action/param, logging in lazily
// and automatically re-authenticating once when the router returns code=1008 (session expired).
func (s *webSession) Call(ctx context.Context, tokenFallback, funcName, action string, param any) (json.RawMessage, int, error) {
	if param == nil {
		param = map[string]any{}
	}
	reqBody, err := json.Marshal(map[string]any{
		"func_name": funcName,
		"action":    action,
		"param":     param,
	})
	if err != nil {
		return nil, 0, err
	}

	doOnce := func() (json.RawMessage, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/Action/call", bytes.NewReader(reqBody))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Content-Type", "application/json;charset=utf-8")
		req.Header.Set("Accept", "application/json")
		if tokenFallback != "" {
			req.Header.Set("Authorization", "Bearer "+tokenFallback)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, resp.StatusCode, err
		}
		return raw, resp.StatusCode, nil
	}

	hasCreds := s.username != "" && s.password != ""
	for attempt := 0; attempt < 2; attempt++ {
		if hasCreds {
			s.mu.Lock()
			if !s.loggedIn {
				if err := s.loginLocked(ctx); err != nil {
					s.mu.Unlock()
					return nil, 0, err
				}
			}
			s.mu.Unlock()
		}

		raw, status, err := doOnce()
		if err != nil {
			return nil, status, fmt.Errorf("ikuai /Action/call transport error: %s", logredact.Redact(err.Error()))
		}
		if status == http.StatusNotFound {
			return nil, http.StatusNotFound, &httpStatusError{status: http.StatusNotFound, msg: "router /Action/call endpoint returned 404"}
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return nil, status, &httpStatusError{status: status, msg: fmt.Sprintf("ikuai /Action/call HTTP %d", status)}
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return json.RawMessage(`{"code":0,"message":"Success"}`), status, nil
		}

		// Detect iKuai session-expired envelope {"code":1008,...} and re-login once.
		var env struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(raw, &env) == nil && env.Code == 1008 && hasCreds && attempt == 0 {
			s.mu.Lock()
			s.loggedIn = false
			reErr := s.loginLocked(ctx)
			s.mu.Unlock()
			if reErr != nil {
				return nil, status, reErr
			}
			continue
		}
		return json.RawMessage(raw), status, nil
	}
	return nil, 0, fmt.Errorf("ikuai /Action/call failed after session refresh")
}

type httpStatusError struct {
	status int
	msg    string
}

func (e *httpStatusError) Error() string   { return e.msg }
func (e *httpStatusError) HTTPStatus() int { return e.status }

// ParseActionEnvelope inspects an /Action/call JSON response and returns the
// business error message if code != 0.
func ParseActionEnvelope(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Errors  json.RawMessage `json:"errors"`
		ErrMSG  string          `json:"ErrMsg"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return fmt.Errorf("decode /Action/call envelope: %w", err)
	}
	if env.Code != 0 {
		msg := env.Message
		if msg == "" {
			msg = env.ErrMSG
		}
		errDetail := strings.TrimSpace(string(env.Errors))
		if errDetail != "" && errDetail != "null" && errDetail != `""` {
			msg = msg + ": " + errDetail
		}
		return fmt.Errorf("/Action/call failed (code=%d): %s", env.Code, logredact.Redact(msg))
	}
	return nil
}

// baseHost extracts the router hostname/IP for UI VNC URL hints.
func baseHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

var _ = logx.ErrKey
