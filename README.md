# MyKomariTheme

一页对比两台 Komari 节点的资源、流量和延迟。点选节点即可单独查看它的卡片、曲线和统计；在图上拖动，比较两个时刻的读数。

[本地预览](#本地预览) · [接入主控](#接入主控) · [蓝图深色](docs/images/desktop-dark.png) · [手机单节点](docs/images/mobile.png) · [MITNC-1.0](LICENSE)

![纸白浅色 · 英文双节点总览，展示网络吞吐、Ping 延迟和指标表](docs/images/desktop-light.png)

<details>
<summary>蓝图深色 · 中文界面、CPU 与内存曲线、线路延迟</summary>

![蓝图深色 · 双节点资源趋势及线路的分位延迟、抖动和丢包率](docs/images/desktop-dark.png)

</details>

<details>
<summary>手机 · 单节点筛选与恢复事件</summary>

<img src="docs/images/mobile.png" width="390" alt="单节点手机视图，显示资源读数、吞吐与延迟曲线及两次状态变化">

</details>

## 本地预览

准备 Go 1.23 或更高版本。截图来自内置演示模式，节点、读数和事件均为模拟数据，无需连接主控。

```bash
git clone https://github.com/Cooper519/MyKomariTheme.git
cd MyKomariTheme
go run . -demo
```

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)。端口被占用时，改用 `go run . -demo -port 8081`。首次打开为英文浅色，右上角可切换中文、深色或暂停刷新。

- **NODES**：查看 CPU、内存、磁盘、交换区、负载和 TCP/UDP 连接数。24 个色块表示过去 24 小时的**分钟采样覆盖率**，灰色表示缺少数据，不能据此判断停机。
- **TELEMETRY**：切换 `15m / 1h / 6h / 24h`，点击图例隐藏或恢复曲线。没有近期 Ping 样本时，右图默认显示 CPU 和内存。
- **DATA MATRIX**：切换指标、线路和最近 30 条状态变化。线路按节点编号；没有探测任务时显示空态。事件保存在内存中，服务重启后重新记录。

## 接入主控

这是独立运行的 Go 只读展示服务，使用 [Komari 1.7.0](https://github.com/komari-monitor/komari/releases/tag/1.7.0) 的 RPC 接口。请在能通过本机回环地址访问主控的环境中运行，不需要向 Komari 后台上传主题包。

将 [source.example.json](source.example.json) 另存为仓库外的私有文件，例如 `~/.config/my-komari-theme/source.json`。仅允许运行服务的用户读取，填入以下配置：

| 字段 | 填写方式 |
| --- | --- |
| `public_host` | 状态页公开域名，不带协议、端口或路径。用于页头和 HTTPS 跳转。 |
| `komari_port` | 主控在 `127.0.0.1` 上的 HTTP 端口，替换示例中的 `0`。 |
| `token` | 仅授予 `nodes:read` 的只读密钥，建议限制来源为回环地址并开启数据脱敏。 |
| `nodes` | 两个不同的节点 UUID，依次为主用和备用。 |
| `labels` | 可选，按相同顺序填写两个公开标签。省略时显示 `Node A` 和 `Node B`。 |

每个标签的 `name` 为 1–12 个字符的公开别名。可选 `region`、`region_zh` 和 `flag`（内置 `DE`、`FR`、`JP`、`US`）。例如：

```json
{ "name": "DE-FRA", "region": "Germany · Frankfurt", "region_zh": "德国 · 法兰克福", "flag": "DE" }
```

**只把愿意公开的信息写进域名和标签。** 节点 UUID、密钥、主控地址和探测目标不进入网页。请勿提交真实配置或直接公开含真实信息的截图。

```bash
go build -trimpath -o komari-status .
./komari-status -config "$HOME/.config/my-komari-theme/source.json"
```

省略 `-config` 时，程序读取 `$CREDENTIALS_DIRECTORY/source.json`。面板默认监听 `127.0.0.1:8080`。对外提供服务时，将独立域名的根路径反向代理到面板端口，并由代理设置 `X-Forwarded-Proto`；不要把主控端口暴露给访客。

## 数据与开发

服务每 5 秒采集实时状态，每 60 秒更新历史。节点离线或报告超过 20 秒时，实时读数显示为 `—`。历史采集失败会保留上次数据。浏览器仅请求同域首页和三个静态资源；关闭 JavaScript 后仍能查看首屏图表和三张表，每 15 秒自动重载。

页面由 [index.html](index.html)、[status.css](status.css)、[status.js](status.js) 和 [mark.svg](mark.svg) 组成，随 Go 程序一起编译。修改后重新运行 `go run . -demo` 即可预览，无需前端构建工具。

```bash
go test ./...
go vet ./...
```

## 许可

采用 [MIT + NO CLAUDE License（MITNC-1.0）](LICENSE)。
