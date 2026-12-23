// 连接信息只在采集端使用。模板仅接收显式指定的公开名称和统计结果。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

type source struct {
	Token      string   `json:"token"`
	Nodes      []string `json:"nodes"`
	KomariPort uint16   `json:"komari_port"`
	PublicHost string   `json:"public_host"`
	Labels     []label  `json:"labels"`
}

// 固定回环地址，只允许配置端口；请求不会跟随重定向或使用环境代理。
func (s source) origin() string {
	return fmt.Sprintf("http://127.0.0.1:%d", s.KomariPort)
}

// 公开域名同时用于页头和 HTTPS 跳转，不从请求头、主控或文件路径推断。
var hostPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

func loadSource(path string) (source, error) {
	if path == "" {
		dir := os.Getenv("CREDENTIALS_DIRECTORY")
		if dir == "" {
			return source{}, errors.New("请用 -config 指定配置文件，或用 -demo 预览")
		}
		path = filepath.Join(dir, "source.json")
	}
	b, err := os.ReadFile(path)
	var cfg source
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		return source{}, errors.New("无法读取配置，请检查文件和 JSON 格式")
	}
	if cfg.KomariPort == 0 || len(cfg.PublicHost) > 253 || !hostPattern.MatchString(cfg.PublicHost) {
		return source{}, errors.New("请输入有效的主控端口和不含协议、路径的公开域名")
	}
	cfg.Token = strings.TrimSpace(cfg.Token)
	for i := range cfg.Nodes {
		cfg.Nodes[i] = strings.TrimSpace(cfg.Nodes[i])
	}
	if cfg.Token == "" || len(cfg.Nodes) != 2 || cfg.Nodes[0] == "" || cfg.Nodes[1] == "" || cfg.Nodes[0] == cfg.Nodes[1] {
		return source{}, errors.New("请配置只读密钥和两个不同的节点 ID")
	}
	if len(cfg.Labels) != 0 && len(cfg.Labels) != len(cfg.Nodes) {
		return source{}, errors.New("公开标签需与两个节点一一对应，或省略 labels")
	}
	for i := range cfg.Labels {
		l := &cfg.Labels[i]
		l.Name = strings.TrimSpace(l.Name)
		if l.Name == "" || utf8.RuneCountInString(l.Name) > 12 || (i > 0 && l.Name == cfg.Labels[0].Name) {
			return source{}, errors.New("请使用两个不同的公开别名，每个 1–12 个字符")
		}
		if l.RegionZH == "" {
			l.RegionZH = l.Region
		}
		l.Flag = strings.ToUpper(l.Flag)
	}
	return cfg, nil
}
