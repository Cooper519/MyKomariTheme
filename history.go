// 历史接口只由后台定时器读取；缓存发布后不可修改。
package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"
)

const (
	day             = 24 * time.Hour
	historyInterval = time.Minute
	recordLimit     = 4000
	historyBytes    = 4 << 20
)

// 1.7.0 的负载按节点分组，延迟则返回扁平记录和按任务计算的全量统计。
type loadReply struct {
	Records map[string][]struct {
		Client   string    `json:"client"`
		Time     time.Time `json:"time"`
		CPU      *float64  `json:"cpu"`
		RAM      *int64    `json:"ram"`
		RAMTotal int64     `json:"ram_total"`
		Down     *int64    `json:"net_in"`
		Up       *int64    `json:"net_out"`
		Load     *float64  `json:"load"`
	} `json:"records"`
}

type pingReply struct {
	Records []struct {
		Client string    `json:"client"`
		Task   int       `json:"task_id"`
		Time   time.Time `json:"time"`
		Value  *int      `json:"value"`
	} `json:"records"`
	Tasks []pingTask `json:"tasks"`
}

// 任务名称也可能包含 IP、域名或业务备注，只读取数字并在视图中另行编号。
type pingTask struct {
	ID       int      `json:"id"`
	Interval int      `json:"interval"`
	Total    int      `json:"total"`
	Latest   *int     `json:"latest"`
	Avg      *float64 `json:"avg"`
	Min      *float64 `json:"min"`
	Max      *float64 `json:"max"`
	P50      *float64 `json:"p50"`
	P99      *float64 `json:"p99"`
	Loss     *float64 `json:"loss"`
}

type latency struct {
	at int64
	ms int
}

type probe struct {
	task   pingTask
	points []latency
}

type history struct {
	load           []sample
	ping           []probe
	loadAt, pingAt time.Time
}

type archive [2]history

func (cfg source) fetchLoad(client *http.Client, id string) ([]sample, error) {
	reply, err := call[loadReply](cfg, client, "common:getRecords", historyParams(id, "load"), historyBytes)
	if err != nil {
		return nil, err
	}
	if reply.Records == nil || len(reply.Records[id]) > recordLimit {
		return nil, errors.New("负载历史结构不符")
	}
	rows := reply.Records[id]
	points := make([]sample, 0, len(rows))
	for _, r := range rows {
		if r.Time.IsZero() || (r.Client != "" && r.Client != id) {
			continue
		}
		p := newSample(r.Time, r.Down, r.Up, r.CPU, r.RAM, r.RAMTotal, r.Load)
		if p.valid() {
			points = append(points, p)
		}
	}
	sort.SliceStable(points, func(i, j int) bool { return points[i].at < points[j].at })
	return points, nil
}

func (cfg source) fetchPing(client *http.Client, id string) ([]probe, error) {
	reply, err := call[pingReply](cfg, client, "common:getRecords", historyParams(id, "ping"), historyBytes)
	if err != nil {
		return nil, err
	}
	if reply.Records == nil || reply.Tasks == nil || len(reply.Records) > recordLimit || len(reply.Tasks) > recordLimit {
		return nil, errors.New("延迟历史结构不符")
	}
	byID := make(map[int][]latency)
	for _, r := range reply.Records {
		if r.Task > 0 && r.Value != nil && !r.Time.IsZero() && (r.Client == "" || r.Client == id) {
			byID[r.Task] = append(byID[r.Task], latency{r.Time.Unix(), *r.Value})
		}
	}
	// 只保留当前仍分配给该节点的线路。有效的空列表会清除已撤销任务的缓存。
	var probes []probe
	seen := make(map[int]bool)
	for _, task := range reply.Tasks {
		if task.ID <= 0 || seen[task.ID] {
			continue
		}
		seen[task.ID] = true
		points := byID[task.ID]
		sort.SliceStable(points, func(i, j int) bool { return points[i].at < points[j].at })
		probes = append(probes, probe{task, points})
	}
	sort.Slice(probes, func(i, j int) bool { return probes[i].task.ID < probes[j].task.ID })
	return probes, nil
}

func historyParams(id, kind string) map[string]any {
	params := map[string]any{"type": kind, "uuid": id, "hours": 24, "maxCount": recordLimit}
	if kind == "load" {
		// 1.7.0 优先使用 start。对齐最早的完整分钟，避免每轮都截掉第一条分钟记录。
		params["start"] = time.Now().UTC().Truncate(time.Minute).Add(-day)
	}
	return params
}

// 某台机器的某类历史失败时，只沿用这一份旧缓存，不能盖掉其他成功结果。
func (srv *server) pollHistory(cfg source, client *http.Client) string {
	var next archive
	if prev := srv.archive.Load(); prev != nil {
		next = *prev
	}
	var failures string
	for i, id := range cfg.Nodes {
		h := &next[i]
		if points, err := cfg.fetchLoad(client, id); err == nil {
			h.load, h.loadAt = points, time.Now()
		} else {
			failures += fmt.Sprintf(" %s 负载：%s；", nodes[i].Name, err)
		}
		if probes, err := cfg.fetchPing(client, id); err == nil {
			h.ping, h.pingAt = probes, time.Now()
		} else {
			failures += fmt.Sprintf(" %s 延迟：%s；", nodes[i].Name, err)
		}
	}
	srv.archive.Store(&next)
	if failures != "" {
		return "历史更新异常：" + failures
	}
	return "双机历史读取正常"
}

func (srv *server) collectHistory(cfg source) {
	client := localClient()
	ticker := time.NewTicker(historyInterval)
	defer ticker.Stop()
	last := ""
	for ; ; <-ticker.C {
		if state := srv.pollHistory(cfg, client); state != last {
			log.Print(state)
			last = state
		}
	}
}
