# HTTP API

管理员请求使用 `Authorization: Bearer <admin_token>`。网页登录会创建 HttpOnly 会话 Cookie。Runner 接入后使用各自的凭据。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/healthz` | 服务状态和版本 |
| POST | `/api/v1/enrollments` | 生成 30 分钟内可用的一次性接入令牌 |
| POST | `/api/v1/enrollments/install` | 为给定 Hub 地址生成 Windows 和 Linux 安装命令 |
| GET | `/api/v1/runners` | 设备、状态、支持的测试和最新指标 |
| GET | `/api/v1/runners/{id}/metrics?limit=180` | 最近的指标，按采样时间升序 |
| POST | `/api/v1/jobs` | 以 `runner_id`、`action` 和 `mode` 提交任务 |
| GET | `/api/v1/jobs?limit=40&status=queued` | 列出任务，可用 `before=<任务ID>` 翻页 |
| GET | `/api/v1/jobs/{id}` | 查询分配结果、状态及最多 32 KiB 的命令输出 |
| GET / POST | `/api/v1/updates/hub` | 查询或用 `{"version":"v0.2.0"}` 更新 Hub |
| POST | `/api/v1/runners/{id}/update` | 用同样的版本请求升级 Runner |

## 生成 Runner 安装命令

向 `POST /api/v1/enrollments/install` 发送 JSON `{"hub_url":"http://192.168.1.20:8080"}`。响应状态为 `201 Created`，字段包括 `token`、以 Unix 毫秒表示的 `expires_at`，以及两个可直接执行的字符串 `commands.linux` 和 `commands.windows`。两条命令共用一个一次性令牌。局域网可用 HTTP 和 Hub 的局域网 IP 地址，公网使用 HTTPS。

## 提交测试任务

`mode` 取 `pool` 时 `runner_id` 是参考设备，取 `direct` 时是指定的执行设备。以下请求会把任务加入队列。

```bash
curl -fsS "$HUB_URL/api/v1/jobs" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"runner_id":"000000000000000000000000","action":"npu-bench","mode":"pool"}'
```
