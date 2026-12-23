// 为两台已选定的 Komari 节点生成公开快照，不转发任何访客请求。
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

const interval = 5 * time.Second

//go:embed index.html
var markup string

//go:embed status.css
var css []byte

//go:embed status.js
var js []byte

//go:embed mark.svg
var icon []byte

// 让 html/template 对 JSON 再按属性上下文转义，避免把动态内容当作 HTML。
var page = template.Must(template.New("status").Funcs(template.FuncMap{
	"json": func(v any) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}).Parse(markup))

// 只解码参与计算的字段。容量用于换算，主机名、累计流量和进程等不进入视图。
type report struct {
	Online      *bool     `json:"online"`
	Updated     time.Time `json:"time"`
	CPU         *float64  `json:"cpu"`
	RAM         *int64    `json:"ram"`
	RAMTotal    int64     `json:"ram_total"`
	Disk        *int64    `json:"disk"`
	DiskTotal   int64     `json:"disk_total"`
	Swap        *int64    `json:"swap"`
	SwapTotal   int64     `json:"swap_total"`
	Down        *int64    `json:"net_in"`
	Up          *int64    `json:"net_out"`
	Load        *float64  `json:"load"`
	Load5       *float64  `json:"load5"`
	Load15      *float64  `json:"load15"`
	Connections *int64    `json:"connections"`
	UDP         *int64    `json:"connections_udp"`
	Uptime      *int64    `json:"uptime"`
	Ping        map[string]struct {
		Latest *int `json:"latest"`
	} `json:"ping"`
}

// 实时和历史各用一个连接池，不使用环境代理，禁止重定向到其他地址。
func localClient() *http.Client {
	return &http.Client{
		Timeout: 3 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// 方法、参数均来自本机调度器。仅返回固定的错误类别，不向日志写入报文。
func call[T any](cfg source, client *http.Client, method string, params any, limit int64) (*T, error) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	if err != nil {
		return nil, errors.New("请求编码失败")
	}
	origin := cfg.origin()
	req, err := http.NewRequest(http.MethodPost, origin+"/api/rpc2", bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("请求初始化失败")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("主控连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("主控返回 HTTP %d", resp.StatusCode)
	}
	var reply struct {
		JSONRPC string    `json:"jsonrpc"`
		ID      int       `json:"id"`
		Result  *T        `json:"result"`
		Error   *struct{} `json:"error"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(raw)) > limit || json.Unmarshal(raw, &reply) != nil ||
		reply.JSONRPC != "2.0" || reply.ID != 1 || reply.Error != nil || reply.Result == nil {
		return nil, errors.New("主控未返回有效快照")
	}
	return reply.Result, nil
}

func (s source) poll(client *http.Client) (map[string]report, error) {
	rows, err := call[map[string]report](s, client, "common:getNodesLatestStatus",
		map[string]any{"uuids": s.Nodes}, 1<<20)
	if err != nil {
		return nil, err
	}
	return *rows, nil
}

type snapshot struct {
	at   time.Time
	body []byte
}

type server struct {
	publicHost string
	demo       bool
	latest     atomic.Pointer[snapshot]
	archive    atomic.Pointer[archive]
}

// 演示与真实采集复用同一条渲染路径。快照完整构建后再一次性发布。
func (srv *server) publish(now time.Time, view dashboard) {
	view.PublicHost, view.Demo = srv.publicHost, srv.demo
	var b bytes.Buffer
	if err := page.Execute(&b, view); err != nil {
		log.Fatal("展示模板渲染失败")
	}
	srv.latest.Store(&snapshot{now, b.Bytes()})
}

// 只有这个协程写实时观测和事件。历史请求在独立协程完成，不占用 5 秒采样预算。
func (srv *server) collect(cfg source) {
	client := localClient()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	live := monitor{labels: cfg.Labels}
	last := ""
	for ; ; <-ticker.C {
		reports, err := cfg.poll(client)
		now := time.Now()
		view := live.buildView(now, cfg.Nodes, reports, srv.archive.Load())
		state := "节点 1：" + view.Cards[0].State.ZH + "，节点 2：" + view.Cards[1].State.ZH
		if err != nil {
			state = err.Error()
		}
		if state != last {
			log.Print(state)
			last = state
		}
		srv.publish(now, view)
	}
}

// 只有首页和三个静态文件。无反向代理、通用文件服务或公开 RPC。
func (srv *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	// 不让边缘节点在只读快照中追加站点分析脚本。
	h.Set("Cache-Control", "private, no-store, no-transform, max-age=0")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	h.Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; img-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'")
	if r.Method != http.MethodGet && r.Method != http.MethodHead || r.URL.RawPath != "" || r.URL.IsAbs() {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var mime string
	switch r.URL.Path {
	case "/":
		p := srv.latest.Load()
		if p == nil || time.Since(p.at) > 3*interval {
			http.Error(w, "Status temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		data, mime = p.body, "text/html; charset=utf-8"
	case "/status.css":
		data, mime = css, "text/css; charset=utf-8"
	case "/status.js":
		data, mime = js, "text/javascript; charset=utf-8"
	case "/mark.svg":
		data, mime = icon, "image/svg+xml"
	default:
		http.NotFound(w, r)
		return
	}
	// 只升级此站的公开路径，不沿用访客传入的域名或查询参数。
	if r.Header.Get("X-Forwarded-Proto") == "http" {
		h.Set("Location", "https://"+srv.publicHost+r.URL.Path)
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	h.Set("Content-Type", mime)
	h.Set("Content-Length", fmt.Sprint(len(data)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	demo := flag.Bool("demo", false, "使用内置模拟数据，不读取凭证或访问主控")
	config := flag.String("config", "", "本地配置文件路径，默认读取系统凭证目录下的 source.json")
	port := flag.Int("port", 8080, "本机展示端口")
	flag.Parse()
	if flag.NArg() != 0 || *port < 1 || *port > 65535 || (*demo && *config != "") {
		flag.Usage()
		os.Exit(2)
	}
	listen := fmt.Sprintf("127.0.0.1:%d", *port)
	srv := server{demo: *demo}
	if srv.demo {
		srv.publicHost = "demo.example.org"
		go srv.collectDemo()
		log.Print("演示模式：仅使用模拟数据")
	} else {
		cfg, err := loadSource(*config)
		if err != nil {
			log.Fatal(err)
		}
		srv.publicHost = cfg.PublicHost
		go srv.collect(cfg)
		go srv.collectHistory(cfg)
	}
	httpd := http.Server{Addr: listen, Handler: &srv, ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	log.Printf("启动 Komari 只读展示：http://%s/，采样间隔 5 秒，日志时间为 UTC", listen)
	if err := httpd.ListenAndServe(); err != nil {
		log.Fatal("回环监听失败")
	}
}
