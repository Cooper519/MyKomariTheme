// 从双机采集结果生成公开的展示模型。模板与前端都拿不到配置、节点 ID 或原始报文。
package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var shanghai = time.FixedZone("UTC+8", 8*3600)

// 只允许此处列出的显示字段从配置进入视图。未设置时不推断地理位置。
type label struct {
	Name     string `json:"name"`
	Region   string `json:"region"`
	RegionZH string `json:"region_zh"`
	Flag     string `json:"flag"`
}

type node struct {
	label
	Code, Role, RoleZH, Tone, RoleTone string
	Index                              int
}

var nodes = [2]node{
	{label{Name: "Node A"}, "n1", "Primary", "主用", "orange", "blue", 1},
	{label{Name: "Node B"}, "n2", "Standby", "备用", "blue", "violet", 2},
}

type state struct{ EN, ZH, Tone, Code string }

var (
	online    = state{"Online", "在线", "ok", "ONLINE"}
	offline   = state{"Offline", "离线", "bad", "OFFLINE"}
	stale     = state{"Stale", "数据延迟", "warn", "STALE"}
	unknown   = state{"Unknown", "状态未知", "gray", ""}
	recovered = state{"Recovered", "恢复在线", "ok", "RECOVERED"}
)

func (r report) status(now time.Time) state {
	switch {
	case r.Online == nil:
		return unknown
	case !*r.Online:
		return offline
	case r.Updated.IsZero() || now.Sub(r.Updated) > 4*interval || r.Updated.Sub(now) > interval:
		return stale
	default:
		return online
	}
}

type event struct {
	Node         node
	At, Duration string
	State        state
}

type monitor struct {
	labels    []label
	live      [2]ring
	last      [2]state
	downSince [2]time.Time
	events    []event
}

// 曲线、事件和筛选共用固定槽位；更换公开别名不会把节点 ID 带到浏览器。
func (m *monitor) nodeAt(i int) node {
	n := nodes[i]
	if len(m.labels) == len(nodes) {
		n.label = m.labels[i]
	}
	return n
}

// 首个快照只建立基线。主控不可用不等于节点下线；中途失去观测时不推算故障时长。
func (m *monitor) observe(i int, now time.Time, current state) {
	previous := m.last[i]
	if current == previous {
		return
	}
	m.last[i] = current
	if current == unknown {
		m.downSince[i] = time.Time{}
		return
	}
	if (current == offline || current == stale) && m.downSince[i].IsZero() {
		m.downSince[i] = now
	}
	if previous == (state{}) {
		return
	}
	e := event{Node: m.nodeAt(i), At: now.In(shanghai).Format("2006-01-02 15:04:05"), Duration: "—", State: current}
	if current == online && !m.downSince[i].IsZero() {
		e.State = recovered
		e.Duration = now.Sub(m.downSince[i]).Round(time.Second).String()
		m.downSince[i] = time.Time{}
	}
	if len(m.events) < 30 {
		m.events = append(m.events, event{})
	}
	copy(m.events[1:], m.events)
	m.events[0] = e
}

type meter struct{ Name, ZH, Tone, Value, Level string }

type card struct {
	node
	State                          state
	Meters                         [4]meter
	Down, Up, PeakDown, PeakUp     string
	Load, Load5, Load15, MeanLoad  string
	TCP, UDP, Uptime, Coverage     string
	Segments                       [24]segment
	Routes                         []route
	probeNumber                    string
	minutes                        int
	metrics                        sample
	disk, connections, uptime, age float64
	p50                            float64
}

type dashboard struct {
	PublicHost   string
	Demo         bool
	Clock, Stamp string
	Cards        [2]card
	Charts       [3]chart
	Events       []event
	Summary      map[string]summary
	Telemetry    telemetry
}

// 各筛选范围的汇总均在服务端算好；网页只切换已脱敏的显示值，不反解析格式化数字。
type summary struct {
	Names                                                               string
	Online, Count, EventCount, RouteCount                               int
	Coverage, Down, Up, CPU, RAM, Disk, Load, Connections, Uptime, Sync string
	P50, First, Second, Loss, RTT, Max95, Jitter                        string
	DownValue, DownUnit                                                 string
	History                                                             string
}

func (m *monitor) buildView(now time.Time, ids []string, reports map[string]report, records *archive) dashboard {
	if records == nil {
		records = &archive{}
	}
	v := dashboard{
		Clock: now.In(shanghai).Format("15:04:05"), Stamp: now.UTC().Format(time.RFC3339),
		Summary: make(map[string]summary), Telemetry: make(telemetry),
	}
	showPing := false
	for i := range nodes {
		n := m.nodeAt(i)
		r := reports[ids[i]]
		status := r.status(now)
		m.observe(i, now, status)
		if status != online {
			r = report{}
		}
		c := &v.Cards[i]
		c.node, c.State = n, status
		c.metrics = newSample(r.Updated, r.Down, r.Up, r.CPU, r.RAM, r.RAMTotal, r.Load)
		c.disk = percent(r.Disk, r.DiskTotal)
		c.Meters = [4]meter{
			usage("CPU", "CPU", "blue", c.metrics.cpu),
			usage("RAM", "内存 RAM", "violet", c.metrics.ram),
			usage("DISK", "磁盘 DISK", "green", c.disk),
			usage("SWAP", "交换区 SWAP", "orange", percent(r.Swap, r.SwapTotal)),
		}
		c.Down, c.Up = rate(c.metrics.down), rate(c.metrics.up)
		c.Load, c.Load5, c.Load15 = number(c.metrics.load, 2), number(value(r.Load5), 2), number(value(r.Load15), 2)
		c.connections = value(r.Connections)
		udp := value(r.UDP)
		c.TCP, c.UDP = "—", number(udp, 0)
		// Komari 1.7.0 的 connections 是 TCP 与 UDP 之和。
		if c.connections >= 0 && udp >= 0 {
			c.TCP = number(max(0, c.connections-udp), 0)
		}
		c.uptime = value(r.Uptime)
		c.Uptime = uptime(c.uptime)
		c.age = missing
		if status == online {
			c.age = max(0, now.Sub(r.Updated).Seconds())
			if c.metrics.valid() {
				m.live[i].record(c.metrics)
			}
		}
		ping := c.routes(now, records[i], r)
		v.Telemetry.collect(now, c, &m.live[i], records[i], ping)
		for _, point := range v.Telemetry["1h"][n.Code+"-rtt"] {
			if point != nil {
				showPing = true
				break
			}
		}
	}
	v.Events = append([]event(nil), m.events...)
	for _, scope := range []string{"all", nodes[0].Code, nodes[1].Code} {
		v.Summary[scope] = v.summarize(scope, now, records)
	}
	for i, kind := range []string{"net", "ping", "compute"} {
		v.Charts[i] = v.chart(kind, showPing)
	}
	return v
}

func (v *dashboard) summarize(scope string, now time.Time, records *archive) summary {
	s := summary{History: "ready", P50: "—"}
	var cpu, ram, disk, load, down, up, connections, elapsed, age, loss, rtt, p95, jitter stat
	var names []string
	minutes := 0
	for i := range v.Cards {
		c := &v.Cards[i]
		if scope != "all" && c.Code != scope {
			continue
		}
		h := records[i]
		if h.loadAt.IsZero() || h.pingAt.IsZero() {
			s.History = "waiting"
		} else if now.Sub(h.loadAt) > 2*historyInterval || now.Sub(h.pingAt) > 2*historyInterval {
			s.History = "cached"
		}
		names = append(names, c.Name)
		s.Count++
		if c.State == online {
			s.Online++
		}
		cpu.add(c.metrics.cpu)
		ram.add(c.metrics.ram)
		disk.add(c.disk)
		load.add(c.metrics.load)
		down.add(c.metrics.down)
		up.add(c.metrics.up)
		connections.add(c.connections)
		elapsed.add(c.uptime)
		age.add(c.age)
		minutes += c.minutes
		if c.p50 >= 0 {
			if s.First == "" {
				s.P50, s.First = number(c.p50, 0), strings.ToUpper(c.Code)
			} else {
				s.Second = strings.ToUpper(c.Code) + " " + millis(c.p50)
			}
		}
		for _, route := range c.Routes {
			s.RouteCount++
			rtt.add(route.latest)
			p95.add(route.p95)
			loss.add(route.loss)
			jitter.add(route.jitter)
		}
	}
	for _, e := range v.Events {
		if scope == "all" || e.Node.Code == scope {
			s.EventCount++
		}
	}
	s.Names = strings.Join(names, " · ")
	s.Coverage = coverageLabel(minutes, s.Count)
	s.CPU, s.RAM, s.Disk = ratio(cpu.mean(), 1), ratio(ram.mean(), 1), ratio(disk.mean(), 1)
	s.Load, s.Uptime = number(load.mean(), 2), uptime(elapsed.high())
	s.Sync = "—"
	if age.n > 0 {
		s.Sync = number(age.high(), 1) + "s"
	}
	// 合计要求每个选中节点都有读数；缺失的节点不能当作零流量或零连接。
	s.Down, s.Up, s.Connections = "—", "—", "—"
	if down.n == s.Count {
		s.Down = rate(down.total())
	}
	s.DownValue, s.DownUnit, _ = strings.Cut(s.Down, " ")
	if up.n == s.Count {
		s.Up = rate(up.total())
	}
	if connections.n == s.Count {
		s.Connections = number(connections.total(), 0)
	}
	s.RTT, s.Max95, s.Jitter, s.Loss = millis(rtt.mean()), millis(p95.high()), millis(jitter.mean()), ratio(loss.mean(), 2)
	return s
}

func value[N int | int64 | float64](n *N) float64 {
	if n == nil || *n < 0 {
		return missing
	}
	return float64(*n)
}

func percent(n *int64, total int64) float64 {
	if n == nil || total <= 0 || *n < 0 || *n > total {
		return missing
	}
	return float64(*n) * 100 / float64(total)
}

func percentage(n *float64) float64 {
	if n == nil || *n > 100 {
		return missing
	}
	return value(n)
}

func usage(name, zh, tone string, v float64) meter {
	m := meter{Name: name, ZH: zh, Tone: tone, Value: ratio(v, 1)}
	if v >= 0 {
		m.Level = number(v, 1)
	}
	return m
}

func number(v float64, digits int) string {
	if v < 0 {
		return "—"
	}
	return strconv.FormatFloat(v, 'f', digits, 64)
}

func ratio(v float64, digits int) string {
	if v < 0 {
		return "—"
	}
	return number(v, digits) + "%"
}

func coverageLabel(minutes, count int) string {
	if minutes == 0 {
		return "—"
	}
	return ratio(100*float64(minutes)/float64(perDay*count), 2)
}

var units = [...]string{"B/s", "KiB/s", "MiB/s", "GiB/s", "TiB/s", "PiB/s", "EiB/s"}

func rateUnit(v float64) (float64, string) {
	divisor := 1.0
	i := 0
	for i < len(units)-1 && math.Round(v/divisor*10) >= 10240 {
		divisor *= 1024
		i++
	}
	return divisor, units[i]
}

func rate(v float64) string {
	if v < 0 {
		return "—"
	}
	d, u := rateUnit(v)
	if d == 1 {
		return number(v, 0) + " " + u
	}
	return number(v/d, 1) + " " + u
}

func uptime(seconds float64) string {
	if seconds < 0 {
		return "—"
	}
	s := int64(seconds)
	switch {
	case s >= 86400:
		return fmt.Sprintf("%dd %02dh", s/86400, s/3600%24)
	case s >= 3600:
		return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
	case s >= 60:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	default:
		return fmt.Sprintf("%ds", s)
	}
}
