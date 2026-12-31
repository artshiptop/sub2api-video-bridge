package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"sub2api-video-bridge/internal/contract"
	"sub2api-video-bridge/internal/platform"
)

//go:embed schema.sql
var schema string

type Config struct {
	Parent string `json:"parent_origin"`
	Listen string `json:"listen"`
	DB     string `json:"database_url"`
	Public string `json:"public_url"`
	Site   string `json:"sub2api_url"`
	Master string `json:"master_key"`
}
type App struct {
	parent                 string
	db                     *pgxpool.Pool
	site                   platform.Sub2API
	provider               contract.Provider
	box                    cipher.AEAD
	public, prefix, origin string
	secure                 bool
	sessions               sync.Map
	debits                 [128]sync.Mutex
	assets                 fs.FS
}
type M = map[string]any
type actor struct {
	UID, KID      int64
	Role, Balance string
}
type handler func(http.ResponseWriter, *http.Request, actor) error
type problem struct {
	status int
	msg    string
}

func (e problem) Error() string  { return e.msg }
func fail(s int, m string) error { return problem{s, m} }

var invalid = fail(400, "请求参数不正确")
var denied = fail(403, "账户状态或权限不允许此操作")
var stale = fail(409, "状态已改变，请刷新后重试")
var missing = fail(404, "未找到记录")

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
func report(w http.ResponseWriter, err error) {
	var p problem
	if !errors.As(err, &p) {
		p = problem{503, "服务暂时不可用，请稍后重试"}
		log.Printf("请求未完成 (%T)", err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(p.status)
	send(w, M{"error": M{"code": fmt.Sprintf("video_%d", p.status), "message": p.msg}})
}
func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		return invalid
	}
	return nil
}
func random() string         { return base64.RawURLEncoding.EncodeToString(randBytes(32)) }
func randBytes(n int) []byte { b := make([]byte, n); rand.Read(b); return b }
func digest(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func (a *App) seal(purpose, value string) string {
	nonce := randBytes(a.box.NonceSize())
	return base64.StdEncoding.EncodeToString(a.box.Seal(nonce, nonce, []byte(value), []byte(purpose)))
}
func (a *App) open(purpose, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	b, err := base64.StdEncoding.DecodeString(value)
	n := a.box.NonceSize()
	if err != nil || len(b) < n {
		return "", errors.New("密文无效")
	}
	data, err := a.box.Open(nil, b[:n], b[n:], []byte(purpose))
	return string(data), err
}
func New(ctx context.Context, c Config, p contract.Provider, assets fs.FS) (*App, error) {
	public := strings.TrimRight(c.Public, "/")
	u, err := url.Parse(public)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/video") || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))) {
		return nil, errors.New("public_url 需要 HTTPS 站点地址，可带 /video 前缀")
	}
	site, err := url.Parse(c.Site)
	if err != nil || site.Host == "" || site.User != nil || site.RawQuery != "" || site.Fragment != "" || (site.Scheme != "http" && site.Scheme != "https") {
		return nil, errors.New("sub2api_url 无效")
	}
	key, err := hex.DecodeString(c.Master)
	if err != nil || len(key) != 32 {
		return nil, errors.New("master_key 无效")
	}
	block, _ := aes.NewCipher(key)
	box, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if c.DB == "" {
		return nil, errors.New("缺少数据库配置")
	}
	cfg, err := pgxpool.ParseConfig(c.DB)
	if err != nil {
		return nil, errors.New("database_url 无效")
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_catalog,video_bridge"
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	cfg.MaxConns = 16
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("无法初始化数据库")
	}
	a := &App{db: db, site: platform.Sub2API{URL: strings.TrimRight(c.Site, "/")}, box: box, assets: assets, provider: p, public: public, prefix: u.Path, origin: u.Scheme + "://" + u.Host, secure: u.Scheme == "https"}
	if c.Parent != "" {
		v, e := url.Parse(c.Parent)
		if e != nil || v.Scheme != "https" || v.User != nil || v.Host == "" || c.Parent != "https://"+v.Host {
			db.Close()
			return nil, errors.New("parent_origin 无效")
		}
		a.parent = c.Parent
	}
	if _, err = db.Exec(ctx, "SELECT id,balance,status,role,deleted_at FROM video_bridge.site_users LIMIT 0"); err != nil {
		db.Close()
		return nil, errors.New("无法连接站点数据库或用户视图不兼容")
	}
	return a, nil
}
func (a *App) Close() { a.db.Close() }
func (a *App) Migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, schema); return err })
}
func (a *App) Drain(ctx context.Context) error {
	if _, err := a.db.Exec(ctx, "UPDATE settings SET enabled=false,revision=revision+1"); err != nil {
		return err
	}
	var n int
	if err := a.db.QueryRow(ctx, "SELECT count(*) FROM orders WHERE due IS NOT NULL OR payment IN ('debit_review','refund_review')").Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return errors.New("尚有未结订单")
	}
	return nil
}
func (a *App) Health(ctx context.Context) error {
	var ok bool
	return a.db.QueryRow(ctx, "SELECT singleton FROM settings WHERE singleton").Scan(&ok)
}

type auditWriter interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func audit(ctx context.Context, tx auditWriter, who int64, act, detail string) error {
	_, err := tx.Exec(ctx, "INSERT INTO audit(actor,action,detail) VALUES($1,$2,$3)", who, act, detail)
	return err
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}
type money = decimal.Decimal
