// 采样、分钟覆盖率和曲线都以报告时间为准，不用网页访问次数补点。
package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	missing = -1.0 // 只在服务内部使用；对外缺测为 null 或横线。
	perDay  = 24 * 60
)

type sample struct {
	at                       int64
	down, up, cpu, ram, load float64
}

func newSample(at time.Time, down, up *int64, cpu *float64, ram *int64, total int64, load *float64) sample {
	return sample{at.Unix(), value(down), value(up), percentage(cpu), percent(ram, total), value(load)}
}

func (p sample) valid() bool {
	return max(p.down, p.up, p.cpu, p.ram, p.load) >= 0
}

type ring struct {
	points     [day/interval + 1]sample
	next, size int
}

func (r *ring) record(p sample) {
	if r.size > 0 && r.points[(r.next+len(r.points)-1)%len(r.points)].at >= p.at {
		return
	}
	r.points[r.next] = p
	r.next = (r.next + 1) % len(r.points)
	r.size = min(len(r.points), r.size+1)
}

// 统计值排除缺测，不把真正的 0 当空值。
type stat struct {
	n         int
	sum, peak float64
}

func (s *stat) add(v float64) {
	if v >= 0 {
		s.n++
		s.sum += v
		s.peak = max(s.peak, v)
	}
}

func (s stat) mean() float64 {
	if s.n == 0 {
		return missing
	}
	return s.sum / float64(s.n)
}

func (s stat) high() float64 {
	if s.n == 0 {
		return missing
	}
	return s.peak
}

func (s stat) total() float64 {
	if s.n == 0 {
		return missing
	}
	return s.sum
}

type segment struct {
	Range, Tone, Ratio string
	Count              int
}

type coverage [perDay]bool

// 最近 1440 个完整分钟分成 24 段，一分钟最多算一次。空小时为灰色而不是 100%。
func (seen *coverage) segments(end int64) ([24]segment, int) {
	var bars [24]segment
	total := 0
	for i := range bars {
		var n int
		for _, ok := range seen[i*60 : (i+1)*60] {
			if ok {
				n++
			}
		}
		start := time.Unix((end-perDay+int64(i)*60)*60, 0).In(shanghai)
		b := segment{Range: start.Format("15:04") + "–" + start.Add(time.Hour).Format("15:04"), Count: n, Tone: "none", Ratio: "—"}
		if n > 0 {
			b.Ratio = fmt.Sprintf("%.1f%%", float64(n)*100/60)
			b.Tone = "warn"
			if n == 60 {
				b.Tone = "ok"
			}
		}
		bars[i] = b
		total += n
	}
	return bars, total
}

type window struct {
	key            string
	duration, step int64
}

var windows = [...]window{{"15m", 900, 60}, {"1h", 3600, 60}, {"6h", 21600, 300}, {"24h", 86400, 900}}

// 每组桶的首尾对应时间窗的两端。未采到任何有效数值的桶留空，画图时从此断开。
type bins struct {
	window
	points []stat
}

func newBins(w window) bins {
	return bins{w, make([]stat, w.duration/w.step+1)}
}

func (b bins) add(age int64, v float64) {
	if age >= 0 && age <= b.duration {
		i := len(b.points) - 1 - int((age+b.step/2)/b.step)
		b.points[i].add(v)
	}
}

func (b bins) series() []*float64 {
	out := make([]*float64, len(b.points))
	for i, s := range b.points {
		if s.n != 0 {
			v := math.Round(s.mean()*100) / 100
			out[i] = &v
		}
	}
	return out
}

// 只有固定曲线名和各时间窗的等距数值进入 data-telemetry，绝不序列化原始 RPC。
type telemetry map[string]map[string][]*float64

func (t telemetry) put(id string, b bins) {
	if t[b.key] == nil {
		t[b.key] = make(map[string][]*float64)
	}
	t[b.key][id] = b.series()
}

// 先合并实时与历史：同一分钟有本机实时报告时优先用它，避免重复计权。
func (t telemetry) collect(now time.Time, c *card, live *ring, h history, ping []latency) {
	end, sec := now.Unix()/60, now.Unix()
	var seen coverage
	var peakIn, peakOut, load stat
	var axes [len(windows)][5]bins
	first := (live.next + len(live.points) - live.size) % len(live.points)
	for i, w := range windows {
		for j := range axes[i] {
			zoom := w
			// 本地积累满短窗后，15m 资源和速率曲线细化到 15 秒；分钟历史不插值。
			if j != 4 && w.key == "15m" && live.size > 0 && live.points[first].at <= sec-w.duration {
				zoom.step = 15
			}
			axes[i][j] = newBins(zoom)
		}
	}
	add := func(p sample) {
		age := sec - p.at
		if age < 0 {
			return
		}
		if m := p.at/60 - (end - perDay); m >= 0 && m < perDay {
			seen[m] = true
		}
		if age > 86400 {
			return
		}
		peakIn.add(p.down)
		peakOut.add(p.up)
		load.add(p.load)
		for i := range axes {
			if age > windows[i].duration {
				continue
			}
			axes[i][0].add(age, p.down)
			axes[i][1].add(age, p.up)
			axes[i][2].add(age, p.cpu)
			axes[i][3].add(age, p.ram)
		}
	}
	for i := 0; i < live.size; i++ {
		add(live.points[(first+i)%len(live.points)])
	}
	local := seen
	currentLocal := live.size > 0 && live.points[(live.next+len(live.points)-1)%len(live.points)].at/60 == end
	for i, p := range h.load {
		m := p.at/60 - (end - perDay)
		if (m >= 0 && m < perDay && local[m]) || (m == perDay && currentLocal) || (i > 0 && h.load[i-1].at == p.at) {
			continue
		}
		add(p)
	}
	for _, p := range ping {
		for i := range axes {
			axes[i][4].add(sec-p.at, float64(p.ms))
		}
	}
	for i := range axes {
		for j, name := range []string{"in", "out", "cpu", "ram", "rtt"} {
			t.put(c.Code+"-"+name, axes[i][j])
		}
	}
	c.Segments, c.minutes = seen.segments(end)
	c.Coverage = coverageLabel(c.minutes, 1)
	c.PeakDown, c.PeakUp = rate(peakIn.high()), rate(peakOut.high())
	c.MeanLoad = number(load.mean(), 2)
}

type line struct {
	ID, Node, Name, Tone, Path string
}

type chart struct {
	Kind, Title, ZH, Tone, Unit string
	Lines                       []line
	Ticks                       [5]string
	Key, Average, Peak          string
	Empty, Hidden               bool
}

// 无脚本时直接绘制 1h 曲线。坐标归一化到 600×160，文字坐标独立排版，窄屏不拉伸。
func (v *dashboard) chart(kind string, showPing bool) chart {
	t := v.Telemetry
	c := chart{Kind: kind, Empty: true}
	for i, n := range nodes {
		add := func(key, name, tone string) {
			c.Lines = append(c.Lines, line{ID: n.Code + "-" + key, Node: n.Code, Name: strings.ToUpper(n.Code) + " " + name, Tone: tone})
		}
		switch kind {
		case "net":
			c.Title, c.ZH, c.Tone = "Network Throughput", "网络吞吐", "blue"
			add("in", "↓", []string{"blue", "violet"}[i])
			add("out", "↑", []string{"green", "orange"}[i])
		case "ping":
			c.Title, c.ZH, c.Tone, c.Hidden = "Ping Latency", "Ping 延迟", "orange", !showPing
			name := "RTT"
			if card := &v.Cards[i]; len(card.Routes) > 1 && card.probeNumber != "" {
				name += " #" + card.probeNumber
			}
			add("rtt", name, []string{"orange", "blue"}[i])
		case "compute":
			c.Title, c.ZH, c.Tone, c.Hidden = "CPU & Memory", "CPU 与内存", "violet", showPing
			add("cpu", "CPU", []string{"blue", "green"}[i])
			add("ram", "RAM", []string{"violet", "orange"}[i])
		}
	}
	var peak, lead stat
	for _, l := range c.Lines {
		var s stat
		for _, x := range t["1h"][l.ID] {
			if x != nil {
				s.add(*x)
			}
		}
		if s.n > 0 {
			peak.add(s.high())
			if c.Empty {
				c.Key, lead, c.Empty = l.Name, s, false
			}
		}
	}
	divisor := 1.0
	c.Unit = "ms"
	if kind == "net" {
		divisor, c.Unit = rateUnit(peak.peak)
	}
	limit := 4 * math.Ceil(max(1, peak.peak/divisor*1.05)/4)
	if kind == "compute" {
		limit, c.Unit = 100, "%"
	}
	for i := range c.Ticks {
		c.Ticks[i] = strconv.FormatFloat(limit*float64(4-i)/4, 'f', 0, 64)
	}
	if !c.Empty {
		c.Average, c.Peak = number(lead.mean()/divisor, 1), number(lead.high()/divisor, 1)
	}
	for i, l := range c.Lines {
		var path strings.Builder
		start := true
		points := t["1h"][l.ID]
		for j, v := range points {
			if v == nil {
				start = true
				continue
			}
			x := 600 * float64(j) / float64(len(points)-1)
			y := 160 * (1 - *v/divisor/limit)
			if start {
				fmt.Fprintf(&path, "M%.1f %.1fh0", x, y)
			} else {
				fmt.Fprintf(&path, "L%.1f %.1f", x, y)
			}
			start = false
		}
		c.Lines[i].Path = path.String()
	}
	return c
}
