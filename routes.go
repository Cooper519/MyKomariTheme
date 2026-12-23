// 延迟统计只使用已分配任务。全量统计采用主控摘要，短窗分位数和抖动来自返回的采样。
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

type route struct {
	Number, RTT, Average, Range, P50, P95, P99, Jitter, Loss string
	latest, p95, jitter, loss                                float64
}

func millis(v float64) string {
	if v < 0 {
		return "—"
	}
	return number(v, 1) + " ms"
}

// 负值代表未收到响应。抖动为相邻成功测量的绝对差均值，丢包处不跨段作差。
func recentStats(points []latency, now int64) (float64, float64) {
	var values []int
	var diffs stat
	last := -1
	for _, p := range points {
		if p.at < now-3600 || p.at > now {
			continue
		}
		if p.ms >= 0 {
			values = append(values, p.ms)
			if last >= 0 {
				diffs.add(math.Abs(float64(p.ms) - float64(last)))
			}
		}
		last = p.ms
	}
	if len(values) == 0 {
		return missing, missing
	}
	sort.Ints(values)
	pos := 0.95 * float64(len(values)-1)
	lo, hi := int(math.Floor(pos)), int(math.Ceil(pos))
	p95 := float64(values[lo]) + (float64(values[hi])-float64(values[lo]))*(pos-float64(lo))
	return p95, diffs.mean()
}

// 图表与 P50 使用同一条代表线路：优先最近一小时有响应的第一条，其次选有历史的线路。
// 历史缓存失效时隐藏实时 RTT；历史曲线仍按原采样时间自然移出窗口。
func (c *card) routes(now time.Time, h history, r report) []latency {
	c.p50 = missing
	best := 0
	var selected []latency
	if now.Sub(h.pingAt) > day {
		return nil
	}
	for i, p := range h.ping {
		task := p.task
		row := route{Number: fmt.Sprintf("%02d", i+1), latest: missing, loss: missing, Average: "—", Range: "—", P50: "—", P99: "—"}
		row.p95, row.jitter = recentStats(p.points, now.Unix())
		row.P95, row.Jitter = millis(row.p95), millis(row.jitter)
		var last latency
		rank := 0
		for _, point := range p.points {
			if point.at > now.Unix() || point.at < now.Unix()-86400 {
				continue
			}
			last = point
			if point.ms >= 0 {
				rank = 1
			}
		}
		if row.p95 >= 0 {
			rank = 2
		}
		p50 := missing
		if task.Total > 0 || last.at > 0 {
			row.loss = percentage(task.Loss)
			if row.loss < 100 && (rank > 0 || (task.Total > 0 && row.loss >= 0)) {
				p50 = value(task.P50)
				row.Average, row.P50, row.P99 = millis(value(task.Avg)), millis(p50), millis(value(task.P99))
				if task.Min != nil && task.Max != nil && *task.Min >= 0 && *task.Max >= *task.Min {
					row.Range = number(*task.Min, 0) + "–" + millis(*task.Max)
				}
			}
		}
		// 1.7.0 的实时摘要会跳过丢包。最后一条探测已丢失时不能沿用上次成功的 RTT。
		if c.State == online && now.Sub(h.pingAt) <= 2*historyInterval && last.at > 0 && last.ms >= 0 &&
			now.Unix()-last.at <= int64(max(120, task.Interval*2)) {
			row.latest = value(task.Latest)
			if stat, ok := r.Ping[strconv.Itoa(task.ID)]; ok && stat.Latest != nil {
				row.latest = value(stat.Latest)
			}
		}
		row.RTT, row.Loss = millis(row.latest), ratio(row.loss, 2)
		c.Routes = append(c.Routes, row)
		if rank > best {
			best, selected, c.p50 = rank, p.points, p50
			c.probeNumber = row.Number
		}
	}
	return selected
}
