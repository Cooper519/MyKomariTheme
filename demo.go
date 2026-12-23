// 演示模式不读配置，不创建主控客户端。用同一组模拟采样驱动各档折线、卡片和数据表。
package main

import (
	"math"
	"sort"
	"time"
)

func (srv *server) collectDemo() {
	m := monitor{labels: []label{
		{Name: "DE-FRA", Region: "Germany · Frankfurt", RegionZH: "德国 · 法兰克福", Flag: "DE"},
		{Name: "FR-PAR", Region: "France · Paris", RegionZH: "法国 · 巴黎", Flag: "FR"},
	}}
	start := time.Now()
	recovery := start.Add(-8 * time.Hour).Truncate(time.Minute)
	m.observe(0, recovery.Add(-time.Hour), online)
	m.observe(0, recovery.Add(-2*time.Minute), offline)
	m.observe(0, recovery, online)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	ids := []string{"demo-a", "demo-b"}
	var records archive
	for now := start; ; now = <-ticker.C {
		rows := make(map[string]report, len(ids))
		for i, id := range ids {
			r := demoReport(i, now.Add(-1200*time.Millisecond))
			elapsed := int64((28+19*i)*86400+6*3600) + int64(now.Sub(start).Seconds())
			r.Uptime = &elapsed
			rows[id] = r
			if now.Sub(records[i].loadAt) >= historyInterval {
				records[i] = demoHistory(i, now, recovery)
			}
		}
		srv.publish(now, m.buildView(now, ids, rows, &records))
	}
}

func demoReport(i int, at time.Time) report {
	x := float64(at.Unix())/60 + 17*float64(i)
	wave := func(period, phase float64) float64 {
		return (1 + math.Sin(2*math.Pi*x/period+phase)) / 2
	}
	burst := math.Pow(wave(29, .8), 5)
	mib := float64(1 << 20)
	down := int64((8 + 12*wave(18, 1) + 4*wave(5, 0) + 33*burst) * mib / (1 + .65*float64(i)))
	up := int64((3 + 7*wave(14, .2) + 3*wave(7, 1) + 19*burst) * mib / (1 + .4*float64(i)))
	cpu := 9 + 12*wave(14, 2) + 4*wave(5, .8) + 27*burst + 5*float64(i)
	ram := int64(370 + 55*wave(35, 2) + 88*burst + 153*float64(i))
	disk, swap := int64(318+i*96), int64(45+i*31)
	load, load5, load15 := cpu/50, .4+wave(17, 1)*.2, .37+wave(37, 2)*.15
	connections, udp := int64(135+cpu*2), int64(18+cpu/2)
	connected := true
	return report{
		Online: &connected, Updated: at, CPU: &cpu, RAM: &ram, RAMTotal: 1000,
		Disk: &disk, DiskTotal: 1000, Swap: &swap, SwapTotal: 1000, Down: &down, Up: &up,
		Load: &load, Load5: &load5, Load15: &load15, Connections: &connections, UDP: &udp,
	}
}

// 生成完整的分钟序列；在第一台节点的演示故障期间保留缺口。
func demoHistory(i int, now, recovery time.Time) history {
	h := history{loadAt: now, pingAt: now}
	p := probe{task: pingTask{ID: 1, Interval: 60, Total: perDay}}
	var values []int
	var successful stat
	for age := perDay; age >= 0; age-- {
		at := now.Add(-time.Duration(age) * time.Minute)
		lost := i == 0 && at.Before(recovery) && !at.Before(recovery.Add(-2*time.Minute))
		if !lost {
			r := demoReport(i, at)
			h.load = append(h.load, newSample(at, r.Down, r.Up, r.CPU, r.RAM, r.RAMTotal, r.Load))
		}
		if age == perDay {
			continue
		}
		x := float64(at.Unix())/60 + float64(i*11)
		ms := 24 + 39*i + int(3*math.Sin(x/4)+2*math.Sin(x/1.8)+14*math.Pow((1+math.Cos(x/5))/2, 12))
		if lost {
			ms = -1
		} else {
			values = append(values, ms)
			successful.add(float64(ms))
		}
		p.points = append(p.points, latency{at: at.Unix(), ms: ms})
	}
	sort.Ints(values)
	n := len(values)
	avg, low, high := successful.mean(), float64(values[0]), successful.high()
	median, p99 := float64(values[n/2]), float64(values[n*99/100])
	loss := 100 * float64(perDay-n) / perDay
	p.task.Latest = &p.points[len(p.points)-1].ms
	p.task.Avg, p.task.Min, p.task.Max = &avg, &low, &high
	p.task.P50, p.task.P99, p.task.Loss = &median, &p99, &loss
	h.ping = []probe{p}
	return h
}
