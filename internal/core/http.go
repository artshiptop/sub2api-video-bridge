package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type session struct {
	UID     int64
	Created time.Time
	Token   string
}

const sessionTTL = 30 * time.Minute

func (a *App) user(ctx context.Context, id int64) (actor, error) {
	var u actor
	err := a.db.QueryRow(ctx, "SELECT id,role,balance::text FROM site_users WHERE id=$1 AND status='active' AND deleted_at IS NULL", id).Scan(&u.UID, &u.Role, &u.Balance)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, denied
	}
	return u, err
}
func (a *App) signIn(w http.ResponseWriter, r *http.Request) error {
	// 菜单参数只是登录线索，身份由原站本人接口返回，绝不采信 user_id。
	// 换账号或登录参数失效时不能继续沿用上一个身份。
	if old, e := r.Cookie("video_bridge"); e == nil {
		a.sessions.Delete(digest(old.Value))
		http.SetCookie(w, &http.Cookie{Name: "video_bridge", Path: a.prefix + "/", MaxAge: -1, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode})
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "cross-site" || (site == "same-site" && a.parent == "") {
		return denied
	}
	token := r.URL.Query().Get("token")
	if len(token) > 8192 {
		return invalid
	}
	uid, err := a.site.Profile(r.Context(), token)
	if err != nil {
		return fail(401, "请从原站重新打开视频中心")
	}
	u, err := a.user(r.Context(), uid)
	if err != nil {
		return err
	}
	if r.URL.Path == "/admin" && u.Role != "admin" {
		return denied
	}
	sid := random()
	a.sessions.Store(digest(sid), session{uid, time.Now(), token})
	http.SetCookie(w, &http.Cookie{Name: "video_bridge", Value: sid, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode, Path: a.prefix + "/", MaxAge: int(sessionTTL.Seconds())})
	w.Header().Set("Location", a.prefix+r.URL.Path)
	w.WriteHeader(http.StatusSeeOther)
	return nil
}
func (a *App) auth(r *http.Request, api bool) (actor, error) {
	ctx := r.Context()
	if api {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !strings.HasPrefix(key, "vb_") {
			return actor{}, fail(401, "请提供视频 Key")
		}
		var uid, kid int64
		err := a.db.QueryRow(ctx, "SELECT user_id,id FROM keys WHERE digest=$1 AND status='active'", digest(key)).Scan(&uid, &kid)
		if errors.Is(err, pgx.ErrNoRows) {
			return actor{}, fail(401, "视频 Key 无效或已停用")
		}
		if err != nil {
			return actor{}, err
		}
		u, err := a.user(ctx, uid)
		u.KID = kid
		return u, err
	}
	expired := fail(401, "请从原站菜单重新进入")
	c, e := r.Cookie("video_bridge")
	if e != nil {
		return actor{}, expired
	}
	sid := digest(c.Value)
	value, ok := a.sessions.Load(sid)
	if !ok {
		return actor{}, expired
	}
	s := value.(session)
	if time.Since(s.Created) > sessionTTL {
		a.sessions.Delete(sid)
		return actor{}, expired
	}
	u, err := a.user(ctx, s.UID)
	if err != nil {
		return actor{}, err
	}
	if strings.HasPrefix(r.URL.Path, "/api/admin/") && u.Role != "admin" {
		return actor{}, denied
	}
	if r.Method == "POST" {
		if r.Header.Get("X-Video-Bridge") != "1" || r.Header.Get("Origin") != a.origin {
			return actor{}, denied
		}
	}
	// 读写都重新核实原站身份，包含浏览器取片。
	if id, err := a.site.Profile(ctx, s.Token); err != nil || id != s.UID {
		a.sessions.Delete(sid)
		return actor{}, expired
	}

	return u, nil
}
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	register := func(pattern string, api bool, h handler) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			// 仅用户取片接口兼容浏览器会话。管理接口始终校验原站身份。
			useKey := api && !(strings.HasSuffix(pattern, "/content") && r.Header.Get("Authorization") == "")
			u, err := a.auth(r, useKey)
			if err == nil {
				err = h(w, r, u)
			}
			if err != nil {
				report(w, err)
			}
		})
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.Health(r.Context()); err != nil {
			report(w, err)
			return
		}
		send(w, M{"ok": true})
	})
	for _, path := range []string{"/admin", "/dashboard"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" {
				if err := a.signIn(w, r); err != nil {
					w.Header().Set("Location", a.prefix+path)
					w.WriteHeader(303)
				}
				return
			}
			page, err := fs.ReadFile(a.assets, "index.html")
			if err != nil {
				report(w, err)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(page)
		})
	}
	mux.Handle("GET /assets/", http.FileServerFS(a.assets))
	register("POST /api/logout", false, func(w http.ResponseWriter, r *http.Request, u actor) error {
		c, _ := r.Cookie("video_bridge")
		a.sessions.Delete(digest(c.Value))
		http.SetCookie(w, &http.Cookie{Name: "video_bridge", Path: a.prefix + "/", MaxAge: -1, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode})
		send(w, M{"ok": true})
		return nil
	})
	register("GET /api/me", false, func(w http.ResponseWriter, r *http.Request, u actor) error {
		send(w, M{"id": u.UID, "role": u.Role, "balance": u.Balance, "public_url": a.public})
		return nil
	})
	register("GET /api/keys", false, a.keys)
	register("POST /api/keys", false, a.keys)
	register("POST /api/keys/{id}", false, a.keys)
	register("POST /api/keys/{id}/reveal", false, a.revealKey)
	register("GET /api/prices", false, a.prices)
	register("GET /api/orders", false, a.orders)
	register("GET /api/admin/orders", false, a.orders)
	register("GET /api/admin/orders/{id}/content", false, a.adminContent)
	register("GET /api/admin/summary", false, a.summary)
	register("GET /api/admin/settings", false, a.settings)
	register("POST /api/admin/settings", false, a.settings)
	register("POST /api/admin/sync", false, a.syncPrices)
	register("GET /api/admin/prices", false, a.prices)
	register("POST /api/admin/prices", false, a.prices)
	register("POST /api/admin/orders/{id}/reconcile", false, a.reconcile)
	register("GET /v1/models", true, a.prices)
	for _, path := range []string{"/v1/videos", "/seedance-relay/api/v3/contents/generations/tasks"} {
		register("POST "+path, true, a.submit)
		register("GET "+path+"/{id}", true, a.query)
	}
	register("GET /v1/videos/{id}/content", true, a.content)
	router := http.StripPrefix(a.prefix, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; object-src 'none'; frame-ancestors 'self' "+a.frameOrigin())
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if !strings.HasPrefix(r.URL.Path, a.prefix+"/") || strings.Contains(r.URL.Path, "//") || strings.Contains(r.URL.Path, "/../") {
			report(w, missing)
			return
		}
		router.ServeHTTP(w, r)
	})
}
func (a *App) frameOrigin() string {
	// 同源默认值。子域名方式不猜测可信父页面，需明确配置。
	return a.parent
}
func (a *App) keys(w http.ResponseWriter, r *http.Request, u actor) error {
	ctx := r.Context()
	if r.Method != "POST" {
		var items json.RawMessage
		err := a.db.QueryRow(ctx, "SELECT coalesce(json_agg(t),'[]') FROM (SELECT id,name,status,prefix,(encrypted_secret <> '') AS recoverable,created_at FROM keys WHERE user_id=$1 ORDER BY id DESC)t", u.UID).Scan(&items)
		if err == nil {
			send(w, M{"items": items})
		}
		return err
	}
	if raw := r.PathValue("id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		var in struct{ Status string }
		if err != nil || decode(r, &in) != nil || (in.Status != "active" && in.Status != "revoked" && in.Status != "disabled") {
			return invalid
		}
		tag, err := a.db.Exec(ctx, "UPDATE keys SET status=$1 WHERE user_id=$2 AND id=$3 AND status!='revoked'", in.Status, u.UID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return missing
		}
		send(w, M{"ok": true})
		return nil
	}
	var in struct{ Name string }
	if decode(r, &in) != nil || strings.TrimSpace(in.Name) == "" || len([]rune(in.Name)) > 64 {
		return invalid
	}
	key := "vb_" + random()
	_, err := a.db.Exec(ctx, "INSERT INTO keys(user_id,name,digest,prefix,encrypted_secret) VALUES($1,$2,$3,$4,$5)", u.UID, strings.TrimSpace(in.Name), digest(key), key[:10], a.seal("video_key", key))
	if err == nil {
		send(w, M{"key": key})
	}
	return err
}

// revealKey 只允许 Key 所属用户显式请求，避免把可长期复制的凭据随列表接口返回。
// 审计记录只保留 Key ID，不把明文写入数据库、日志或响应之外的任何地方。
func (a *App) revealKey(w http.ResponseWriter, r *http.Request, u actor) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return invalid
	}
	var secret string
	err = pgx.BeginFunc(r.Context(), a.db, func(tx pgx.Tx) error {
		var encrypted, status string
		if err := tx.QueryRow(r.Context(), "SELECT encrypted_secret,status FROM keys WHERE user_id=$1 AND id=$2 FOR SHARE", u.UID, id).Scan(&encrypted, &status); errors.Is(err, pgx.ErrNoRows) {
			return missing
		} else if err != nil {
			return err
		}
		if status == "revoked" {
			return fail(409, "已撤销的视频 Key 无法查看")
		}
		if encrypted == "" {
			// 早期版本只保存摘要，无法从摘要反推出旧 Key，避免伪造一个新值造成误解。
			return fail(409, "此视频 Key 由旧版本创建，无法恢复，请重新创建")
		}
		secret, err = a.open("video_key", encrypted)
		if err != nil || !strings.HasPrefix(secret, "vb_") {
			return errors.New("视频 Key 密文无效")
		}
		return audit(r.Context(), tx, u.UID, "key.reveal", fmt.Sprintf("key_id=%d", id))
	})
	if err != nil {
		return err
	}
	send(w, M{"key": secret})
	return nil
}
