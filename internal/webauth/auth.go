package webauth

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

type Config struct {
	ForceSecureCookie bool // when true, always set Secure flag on cookies regardless of request scheme
	ServiceName       string
	Username          string
	Password          string
	CookieName        string
	LoginPath         string
	DefaultNextURL    string
	SessionTTL        time.Duration
}

type session struct {
	Username string
	Expires  time.Time
}

type Manager struct {
	cfg      Config
	mu       sync.RWMutex
	sessions map[string]session
}

type loginPageData struct {
	ServiceName string
	NextURLJS   template.JS
}

func New(cfg Config) *Manager {
	if cfg.LoginPath == "" {
		cfg.LoginPath = "/login"
	}
	if cfg.DefaultNextURL == "" {
		cfg.DefaultNextURL = "/"
	}
	if cfg.CookieName == "" {
		cfg.CookieName = "cqyd_session"
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 12 * time.Hour
	}
	return &Manager{
		cfg:      cfg,
		sessions: map[string]session{},
	}
}

func (m *Manager) Page(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := m.currentUser(r); !ok {
			target := m.cfg.LoginPath + "?next=" + url.QueryEscape(requestURI(r))
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		next.ServeHTTP(w, r)
	})
}

func (m *Manager) API(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := m.currentUser(r); !ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": "unauthorized",
			})
			return
		}
		next(w, r)
	}
}

// safeLocalRedirectPath validates and normalizes a local redirect path.
// Only single-slash relative paths are allowed; absolute URLs, protocol-relative
// URLs, backslash paths, path traversal, and control characters are rejected.
func safeLocalRedirectPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.Contains(raw, "\\") || strings.ContainsAny(raw, "\r\n\t\x00") {
		return ""
	}
	clean := path.Clean(raw)
	if !strings.HasPrefix(clean, "/") {
		return ""
	}
	if strings.Contains(clean, "..") && !strings.HasPrefix(clean, "/..") {
		// path.Clean already resolves .. but we double-check
		if strings.Count(clean, "..") > 1 {
			return ""
		}
	}
	return clean
}

func (m *Manager) HandleLoginPage(w http.ResponseWriter, r *http.Request) {
	nextURL := strings.TrimSpace(r.URL.Query().Get("next"))
	if nextURL == "" || !strings.HasPrefix(nextURL, "/") || strings.HasPrefix(nextURL, "//") {
		nextURL = m.cfg.DefaultNextURL
	}
	if safe := safeLocalRedirectPath(nextURL); safe != "" {
		nextURL = safe
	} else {
		nextURL = m.cfg.DefaultNextURL
	}
	if _, ok := m.currentUser(r); ok {
		// #nosec G710 -- safeLocalRedirectPath only allows normalized local absolute paths.
		http.Redirect(w, r, nextURL, http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Safe: nextURL is validated by safeLocalRedirectPath; json.Marshal handles JS escaping.
	nextJSON, _ := json.Marshal(nextURL)
	_ = loginPage.Execute(w, loginPageData{
		ServiceName: m.cfg.ServiceName,
		NextURLJS:   template.JS(nextJSON), // #nosec G203 -- nextJSON is produced by json.Marshal and embedded as a JS string literal.
	})
}

func (m *Manager) HandleLoginAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(payload.Username) != m.cfg.Username || payload.Password != m.cfg.Password {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "invalid username or password",
		})
		return
	}
	token := randomToken()
	expires := time.Now().UTC().Add(m.cfg.SessionTTL)
	m.mu.Lock()
	m.sessions[token] = session{
		Username: m.cfg.Username,
		Expires:  expires,
	}
	m.mu.Unlock()
	// #nosec G124 -- Secure is forced in production config or inferred from HTTPS/X-Forwarded-Proto; local HTTP dev must still work.
	http.SetCookie(w, &http.Cookie{
		Name:     m.cfg.CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   m.cfg.ForceSecureCookie || requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   int(m.cfg.SessionTTL.Seconds()),
	})
	writeJSON(w, map[string]any{
		"ok":       true,
		"username": m.cfg.Username,
		"expires":  expires,
	})
}

func (m *Manager) HandleLogoutAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if cookie, err := r.Cookie(m.cfg.CookieName); err == nil {
		m.mu.Lock()
		delete(m.sessions, cookie.Value)
		m.mu.Unlock()
	}
	// #nosec G124 -- Secure is forced in production config or inferred from HTTPS/X-Forwarded-Proto; local HTTP dev must still work.
	http.SetCookie(w, &http.Cookie{
		Name:     m.cfg.CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   m.cfg.ForceSecureCookie || requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	})
	writeJSON(w, map[string]any{"ok": true})
}

func (m *Manager) HandleSessionAPI(w http.ResponseWriter, r *http.Request) {
	username, ok := m.currentUser(r)
	writeJSON(w, map[string]any{
		"authenticated": ok,
		"username":      username,
		"service":       m.cfg.ServiceName,
	})
}

func (m *Manager) HandleSessionUser(r *http.Request) (string, bool) {
	return m.currentUser(r)
}

func (m *Manager) SetSession(w http.ResponseWriter, r *http.Request, username string) {
	m.mu.Lock()
	token := randomSessionToken()
	m.sessions[token] = session{Username: username, Expires: time.Now().Add(m.cfg.SessionTTL)}
	m.mu.Unlock()
	// #nosec G124 -- Secure is forced in production config or inferred from HTTPS/X-Forwarded-Proto; local HTTP dev must still work.
	http.SetCookie(w, &http.Cookie{
		Name:     m.cfg.CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   m.cfg.ForceSecureCookie || requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(m.cfg.SessionTTL / time.Second),
	})
}

func requestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	return proto == "https"
}

func randomSessionToken() string { b := make([]byte, 16); rand.Read(b); return fmt.Sprintf("%x", b) }

func (m *Manager) currentUser(r *http.Request) (string, bool) {
	cookie, err := r.Cookie(m.cfg.CookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return "", false
	}
	m.mu.RLock()
	current, ok := m.sessions[cookie.Value]
	m.mu.RUnlock()
	if !ok || current.Expires.Before(time.Now().UTC()) {
		if ok {
			m.mu.Lock()
			delete(m.sessions, cookie.Value)
			m.mu.Unlock()
		}
		return "", false
	}
	return current.Username, true
}

func requestURI(r *http.Request) string {
	if r.URL == nil {
		return "/"
	}
	if r.URL.RequestURI() == "" {
		return "/"
	}
	return r.URL.RequestURI()
}

func randomToken() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.ServiceName}} 登录</title>
  <style>
    :root {
      --paper: #f8f5f0;
      --paper-warm: #fffaf0;
      --paper-deep: #faf0e6;
      --ink: #1a1a1a;
      --ink-2: #333333;
      --ink-3: #666666;
      --ink-4: #999999;
      --line: rgba(51, 51, 51, 0.18);
      --seal: #c41e3a;
      --seal-dark: #8f152a;
      --gold: #d4af37;
      --ease: cubic-bezier(0.19, 1, 0.22, 1);
    }
    * { box-sizing: border-box; }
    html, body { min-height: 100%; }
    body {
      margin: 0;
      min-height: 100vh;
      overflow: hidden;
      font-family: "Noto Serif SC", "ZCOOL XiaoWei", serif;
      color: var(--ink);
      background:
        radial-gradient(circle at 15% 12%, rgba(26,26,26,0.08), transparent 18rem),
        radial-gradient(circle at 88% 18%, rgba(196,30,58,0.06), transparent 14rem),
        linear-gradient(135deg, rgba(255,255,255,0.62), transparent 36%),
        url("https://www.transparenttextures.com/patterns/p6.png"),
        var(--paper);
    }
    body::before,
    body::after {
      content: "";
      position: fixed;
      pointer-events: none;
    }
    body::before {
      left: 0;
      right: 0;
      bottom: 0;
      height: 34vh;
      opacity: 0.32;
      filter: blur(10px);
      background: linear-gradient(to top, rgba(26,26,26,0.14), transparent 72%);
      clip-path: polygon(0 70%, 10% 58%, 18% 68%, 31% 42%, 44% 64%, 57% 36%, 70% 59%, 82% 44%, 100% 62%, 100% 100%, 0 100%);
    }
    body::after {
      right: 8vw;
      top: 10vh;
      width: min(34vw, 440px);
      height: min(34vw, 440px);
      border-radius: 999px;
      opacity: 0.48;
      filter: blur(22px);
      background: radial-gradient(circle, rgba(26,26,26,0.12), rgba(26,26,26,0.04) 42%, transparent 68%);
    }
    .vertical-text { writing-mode: vertical-rl; text-orientation: mixed; }
    .font-seal { font-family: "ZCOOL KuaiLe", cursive; }
    .page {
      position: relative;
      z-index: 1;
      min-height: 100vh;
      display: grid;
      grid-template-columns: minmax(72px, 12vw) minmax(0, 1fr) minmax(72px, 12vw);
      align-items: center;
      gap: 24px;
      padding: 44px 28px;
    }
    nav {
      align-self: stretch;
      display: flex;
      align-items: center;
      justify-content: center;
      color: rgba(51,51,51,0.48);
      font-family: "Ma Shan Zheng", cursive;
      font-size: 22px;
      letter-spacing: 0.08em;
    }
    .nav-mark {
      min-height: 260px;
      padding: 20px 10px;
      border-left: 1px solid rgba(51,51,51,0.14);
      border-right: 1px solid rgba(51,51,51,0.08);
    }
    main {
      width: min(1020px, 100%);
      margin: 0 auto;
      display: grid;
      grid-template-columns: minmax(0, 1fr) minmax(340px, 430px);
      gap: clamp(34px, 6vw, 86px);
      align-items: center;
    }
    header {
      min-height: 560px;
      display: flex;
      flex-direction: column;
      justify-content: center;
      align-items: flex-start;
      padding: 36px 0;
    }
    .kicker {
      display: inline-flex;
      align-items: center;
      gap: 10px;
      color: var(--ink-3);
      font-size: 14px;
      letter-spacing: 0.16em;
      margin-bottom: 26px;
    }
    .kicker::before {
      content: "";
      width: 46px;
      height: 1px;
      background: rgba(196,30,58,0.7);
    }
    h1 {
      margin: 0;
      color: var(--ink);
      font-family: "Liu Jian Mao Cao", cursive;
      font-size: clamp(74px, 10vw, 132px);
      font-weight: 400;
      line-height: 0.95;
      letter-spacing: 0.06em;
    }
    .subtitle {
      margin: 24px 0 0;
      max-width: 540px;
      color: var(--ink-3);
      font-family: "Ma Shan Zheng", cursive;
      font-size: clamp(26px, 3vw, 40px);
      line-height: 1.5;
    }
    .poem {
      margin-top: 56px;
      color: rgba(51,51,51,0.42);
      font-family: "Zhi Mang Xing", cursive;
      font-size: 30px;
      letter-spacing: 0.14em;
    }
    .panel {
      position: relative;
      padding: 38px 34px 32px;
      border: 1px solid var(--line);
      background: rgba(255,250,240,0.78);
      box-shadow: 0 28px 90px rgba(26,26,26,0.14);
      overflow: hidden;
      animation: inkIn 1.8s var(--ease);
    }
    .panel::before {
      content: "";
      position: absolute;
      inset: 0;
      opacity: 0.5;
      pointer-events: none;
      background:
        linear-gradient(90deg, rgba(26,26,26,0.18), transparent 2px) left top / 8px 100% no-repeat,
        radial-gradient(circle at 90% 16%, rgba(26,26,26,0.12), transparent 86px);
    }
    .seal {
      position: absolute;
      right: 30px;
      top: 28px;
      width: 62px;
      height: 62px;
      display: grid;
      place-items: center;
      background: var(--seal);
      color: white;
      box-shadow: inset 0 0 15px rgba(0,0,0,0.3);
      transform: rotate(4deg);
      transition: transform 0.9s var(--ease);
      font-family: "ZCOOL KuaiLe", cursive;
      font-size: 22px;
      line-height: 1.1;
    }
    .panel:hover .seal { transform: rotate(0deg); }
    .panel h2 {
      position: relative;
      margin: 0 82px 8px 0;
      font-family: "Ma Shan Zheng", cursive;
      font-size: 38px;
      font-weight: 400;
      color: var(--ink);
    }
    .hint {
      position: relative;
      margin: 0 0 28px;
      color: var(--ink-3);
      line-height: 1.9;
      font-size: 15px;
    }
    form {
      position: relative;
      display: grid;
      gap: 18px;
    }
    label {
      display: grid;
      gap: 8px;
      color: var(--ink-3);
      font-size: 13px;
      font-weight: 700;
      letter-spacing: 0.14em;
    }
    input {
      width: 100%;
      min-height: 50px;
      padding: 12px 14px;
      border: 1px solid rgba(51,51,51,0.22);
      border-radius: 2px;
      background: rgba(255,255,240,0.62);
      color: var(--ink);
      font: inherit;
      outline: none;
      transition: all 0.7s var(--ease);
    }
    input:hover { border-color: rgba(51,51,51,0.38); background: rgba(255,255,240,0.82); }
    input:focus {
      border-color: var(--seal);
      background: rgba(255,255,240,0.94);
      box-shadow: 0 0 0 3px rgba(196,30,58,0.16);
    }
    button {
      min-height: 50px;
      margin-top: 6px;
      border: 1px solid var(--seal);
      border-radius: 2px;
      background: var(--seal);
      color: #fff;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
      letter-spacing: 0.08em;
      transition: all 0.7s var(--ease);
    }
    button:hover {
      background: var(--seal-dark);
      border-color: var(--seal-dark);
      transform: translateY(-2px);
      box-shadow: 0 16px 34px rgba(196,30,58,0.2);
    }
    button:active { transform: translateY(0) scale(0.99); }
    button:disabled { cursor: wait; opacity: 0.7; transform: none; }
    button:focus-visible, input:focus-visible {
      outline: 2px solid var(--seal);
      outline-offset: 3px;
    }
    .status {
      position: relative;
      min-height: 22px;
      margin-top: 14px;
      color: var(--seal);
      font-size: 14px;
      line-height: 1.6;
    }
    footer {
      position: relative;
      margin-top: 22px;
      padding-top: 18px;
      border-top: 1px solid rgba(51,51,51,0.12);
      color: var(--ink-4);
      font-size: 12px;
      line-height: 1.8;
    }
    .ink-ripple {
      position: fixed;
      left: 0;
      top: 0;
      width: 18px;
      height: 18px;
      border-radius: 999px;
      pointer-events: none;
      z-index: 99;
      background: radial-gradient(circle, rgba(26,26,26,0.32), rgba(26,26,26,0.18) 35%, transparent 70%);
      filter: blur(1px);
      transform: translate(-50%, -50%) scale(0.2);
      animation: inkRipple 1.4s var(--ease) forwards;
    }
    @keyframes inkIn {
      from { opacity: 0; filter: blur(14px); transform: translateY(22px); }
      to { opacity: 1; filter: blur(0); transform: translateY(0); }
    }
    @keyframes inkRipple {
      to { opacity: 0; filter: blur(10px); transform: translate(-50%, -50%) scale(11); }
    }
    @media (max-width: 900px) {
      body { overflow: auto; }
      .page { display: block; padding: 28px 18px; }
      nav { display: none; }
      main { grid-template-columns: 1fr; gap: 22px; }
      header { min-height: auto; padding: 38px 0 12px; }
      .poem { margin-top: 28px; }
      .panel { padding: 30px 24px 26px; }
    }
    @media (prefers-reduced-motion: reduce) {
      *, *::before, *::after { animation-duration: 0.001ms !important; transition-duration: 0.001ms !important; }
    }
    :root {
      --bg: #f8fafc;
      --surface: #ffffff;
      --surface-2: #f1f5f9;
      --text: #0f172a;
      --text2: #475569;
      --text3: #64748b;
      --line: #e2e8f0;
      --primary: #2563eb;
      --primary-hover: #1d4ed8;
      --ease: cubic-bezier(.2,.8,.2,1);
    }
    body {
      overflow: auto;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", Arial, sans-serif;
      background: linear-gradient(180deg, #f8fafc 0, #f1f5f9 100%);
      color: var(--text);
    }
    body::before, body::after, .seal, .poem, nav { display: none; }
    .page {
      min-height: 100vh;
      display: grid;
      grid-template-columns: 1fr;
      place-items: center;
      padding: 32px;
    }
    main {
      width: min(980px, 100%);
      display: grid;
      grid-template-columns: minmax(0, 1fr) 430px;
      gap: 32px;
      align-items: center;
    }
    header {
      min-height: auto;
      padding: 0;
    }
    .kicker {
      margin-bottom: 14px;
      color: var(--primary);
      font-size: 12px;
      font-weight: 800;
      letter-spacing: .08em;
      text-transform: uppercase;
    }
    .kicker::before { display: none; }
    h1 {
      font-family: inherit;
      font-size: clamp(42px, 6vw, 70px);
      font-weight: 800;
      line-height: 1.05;
      letter-spacing: -.03em;
      color: var(--text);
    }
    .subtitle {
      margin-top: 20px;
      font-family: inherit;
      font-size: 17px;
      line-height: 1.7;
      color: var(--text2);
      max-width: 560px;
    }
    .panel {
      padding: 32px;
      border: 1px solid var(--line);
      border-radius: 16px;
      background: var(--surface);
      box-shadow: 0 1px 2px rgba(15,23,42,.06), 0 16px 40px rgba(15,23,42,.08);
      animation: inkIn .22s var(--ease);
    }
    .panel::before { display: none; }
    .panel h2 {
      margin: 0 0 8px;
      font-family: inherit;
      font-size: 24px;
      font-weight: 800;
      color: var(--text);
    }
    .hint {
      margin-bottom: 24px;
      color: var(--text2);
      line-height: 1.7;
    }
    form { gap: 16px; }
    label {
      gap: 8px;
      color: var(--text3);
      font-size: 12px;
      font-weight: 800;
      letter-spacing: .06em;
      text-transform: uppercase;
    }
    input {
      min-height: 46px;
      border: 1px solid #cbd5e1;
      border-radius: 10px;
      background: var(--surface);
      color: var(--text);
      padding: 10px 13px;
      transition: border-color .18s var(--ease), box-shadow .18s var(--ease);
    }
    input:hover { border-color: #94a3b8; background: var(--surface); }
    input:focus {
      border-color: var(--primary);
      background: var(--surface);
      box-shadow: 0 0 0 3px rgba(37,99,235,.18);
    }
    button {
      min-height: 46px;
      border: 1px solid var(--primary);
      border-radius: 10px;
      background: var(--primary);
      color: #fff;
      font-weight: 800;
      letter-spacing: 0;
      transition: all .18s var(--ease);
    }
    button:hover {
      background: var(--primary-hover);
      border-color: var(--primary-hover);
      transform: translateY(-1px);
      box-shadow: 0 10px 22px rgba(37,99,235,.18);
    }
    button:focus-visible, input:focus-visible {
      outline: 2px solid var(--primary);
      outline-offset: 2px;
    }
    .status { color: #dc2626; }
    footer {
      border-top: 1px solid var(--line);
      color: var(--text3);
    }
    @media (max-width: 860px) {
      .page { padding: 24px 16px; }
      main { grid-template-columns: 1fr; }
      .panel { padding: 24px; }
    }
  </style>
</head>
<body>
  <div class="page">
    <nav aria-label="登录导引"><div class="vertical-text nav-mark">安全访问 / cqyd</div></nav>
    <main>
      <header>
        <div class="kicker">CQYD ACCESS</div>
        <h1>{{.ServiceName}}</h1>
        <p class="subtitle">凭账号入境，继续访问后台、资源池与展示页面。</p>
        <p class="poem">虚实相生 · 有据可循</p>
      </header>
      <section class="panel" aria-label="登录表单">
        <div class="seal vertical-text">入境</div>
        <h2>登录</h2>
        <p class="hint">请输入账号与密码，验证通过后回到原访问页面。</p>
        <form id="login_form">
          <label>用户名
            <input id="username" autocomplete="username" value="admin">
          </label>
          <label>密码
            <input id="password" type="password" autocomplete="current-password">
          </label>
          <button id="login_btn" type="submit">登录</button>
        </form>
        <div id="status" class="status"></div>
        <footer>默认账号通常为 admin；如安装时改过环境变量，请使用安装时设置的账号密码。</footer>
      </section>
    </main>
    <nav aria-label="当前页面"><div class="vertical-text nav-mark" style="color: rgba(196,30,58,0.72)">登录 / Login</div></nav>
  </div>
  <script>
    const nextURL = {{.NextURLJS}};
    const form = document.getElementById('login_form');
    const loginButton = document.getElementById('login_btn');
    const status = document.getElementById('status');
    async function login() {
      status.textContent = '';
      loginButton.disabled = true;
      loginButton.textContent = '登录中...';
      const payload = {
        username: document.getElementById('username').value.trim(),
        password: document.getElementById('password').value
      };
      try {
        const res = await fetch('/api/auth/login', {
          method: 'POST',
          credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        });
        if (!res.ok) {
          let message = '登录失败';
          try {
            const data = await res.json();
            message = data.error || message;
          } catch (_) {
            const text = await res.text();
            message = text || message;
          }
          throw new Error(message);
        }
        location.href = nextURL || '/';
      } finally {
        loginButton.disabled = false;
        loginButton.textContent = '登录';
      }
    }
    form.addEventListener('submit', event => {
      event.preventDefault();
      login().catch(err => {
        status.textContent = err.message;
      });
    });
    document.addEventListener('click', event => {
      const target = event.target.closest('button,input');
      if (!target) return;
      target.style.transform = 'scale(0.99)';
      setTimeout(() => { target.style.transform = ''; }, 140);
    }, true);
  </script>
</body>
</html>`))
