# YOYO 积分盲盒抽奖系统

基于 **Go (`Gin`) + `modernc.org/sqlite` + React (`Vite`)** 实现的积分兑换盲盒抽奖 Demo。

## 核心亮点

- **4 服务物理隔离**：单进程模块化单体（Modular Monolith），`member` / `points` / `inventory` / `lottery` 各自独占独立 `.db` 文件（`member.db`、`points.db`、`inventory.db`、`lottery.db`），杜绝跨库 `JOIN` 和共享事务。
- **防超卖与幂等**：
  - 库存中心原子 SQL `UPDATE prize_stocks SET stock = stock - 1 WHERE prize_id = ? AND stock > 0`；
  - 积分流水与库存流水均使用 `biz_no UNIQUE` 约束保证幂等；
  - 主动退款采用原子状态流转 `WON_UNSHIPPED → REFUNDING` 防并发重复退款。
- **R4 异常自动退分（Saga 补偿）**：后台支持一键注入库存故障，演示扣分已落库但库存扣减失败后，自动调用权益服务退还 100 积分并留下完整流水。
- **R5 透明实时抽奖箱（默认策略 B）**：抽前实时公示各档余量与动态有效概率；单档售罄为**可逆状态**（退货回补后自动重新入池）；预留显式「活动停止/恢复」接口与二期「积分商店」演进接口；代码同时支持 A / B / C 三种策略用于对照仿真。
- **内置运营与校验台**：实时库存监控、四方对账核验、以及真实调用 Go 后端 `lottery.PickPrize` 的 **100,000 次无库存上限卡方拟合优度检验（$\chi^2$）**。

## 一键启动（本地）

```bash
# 1. 构建前端
cd web && npm install && npm run build && cd ..

# 2. 启动单二进制后端（同时托管 API 与前端静态资源）
go run ./cmd/server -addr :8080 -data-dir ./data -web-dist ./web/dist
```

打开浏览器访问 `http://localhost:8080`（默认进入「抽盒大厅」，右上角可切换「运营与校验台」）。

## 运行测试与仿真脚本

```bash
# 单元测试 + 并发防超卖 + 幂等退款 + 卡方概率验证
go test -v ./...

# 第 4 节 200 人 × 2000 次抽奖仿真（对比策略 B / A / C + 四方对账）
go run ./cmd/sim
```

## Debian 部署（适配 `cloudflared` tunnel）

```bash
cd web && npm run build && cd ..
GOOS=linux GOARCH=amd64 go build -o miniso-yoyo-server ./cmd/server
# 将 miniso-yoyo-server 与 web/dist 上传至 /opt/miniso-yoyo，使用 deploy/miniso-yoyo.service 守护即可
```

## 学习与文档

- [学习通关手册（交互式 HTML）](docs/learning-guide.html)
- [讨论纪要与关键决策记录](docs/discussion-notes.md)
- [数据验证结论报告（基于 cmd/sim 真实输出）](docs/data-report.md)
