# YOYO 积分盲盒抽奖系统 · 讨论纪要与关键决策记录

> 用于保留架构演进脉络、产品取舍思路，以及后续整理《设计说明》与《AI 使用说明》（提交物 #5）的真实素材。

## 1. 技术栈与个人长板定位
- **选型**：Go (`Gin`) + `modernc.org/sqlite` + React (`Vite`)。
- **部署环境**：Debian 现成服务器，`systemd` 守护单二进制（托管 React `dist/`），通过已有 `cloudflared tunnel` 穿透暴露，无需 Nginx 反代。
- **个人定位**：端到端产品型全栈（能从需求分析一路做到代码、部署、上线）。不硬套复杂分布式组件，强调**边界清晰、逻辑可解释、产品与合规意识扎实**。

## 2. 后端架构决策（从 `salon-management` 演进）
- **之前做法**：横向分层 + 单 SQLite 文件 + 跨表 `JOIN` + 共享 `sql.Tx` 事务。
- **本次演进**：单进程模块化单体（Modular Monolith）+ **4 个垂直领域包 + 4 个物理隔离 SQLite 文件**：
  - `internal/member` → `member.db`（手机号唯一约束）
  - `internal/points` → `points.db`（积分账户 + 流水，`biz_no` 唯一索引幂等）
  - `internal/inventory` → `inventory.db`（原子 SQL `WHERE stock > 0` 防超卖 + 退货回补流水）
  - `internal/lottery` → `lottery.db`（活动配置、中奖订单、Saga 异常自动退分补偿）
  - `internal/reconcile` → 四方对账核验器
  - `internal/shop` → 积分商城尾货直兑演进预留接口（`GET /api/shop/items`，无交易逻辑）
- **关键工程防坑**：
  - SQLite DSN 开启 `WAL` + `busy_timeout(5000)` + `synchronous(NORMAL)`，且每个独立 `.db` 使用 `SetMaxOpenConns(1)` 消除并发 `SQLITE_BUSY`。
  - 积分统一 `int64`，抽奖概率统一万分比整数权重（`100 / 500 / 2000 / 7400`，总和 `10000`），避免 `float64` 精度误差。
  - 公开 GitHub 仓库不放入任何带水印的题目原图或逐字题干。

## 3. R5 产品决策（核心亮点）
- **反对 A（静默降级谢谢参与）**：涉嫌暗改概率，违背国家市监总局《盲盒经营行为规范指引（试行）》透明公示要求，严重损害 YOYO 原创 IP 的长期品牌信任。
- **反对僵硬的自动 C 封盘**：IP 消费中冲动消费占比高；仅因少数大奖耗尽就自动关停整个活动会损失剩余奖品的动销与热度。
- **最终拍板：透明公示版策略 B（模拟真实抽奖箱）+ 运营显式停盘接口 + 积分商城预留位**
  - 单档 `stock == 0` 是**可逆状态**：抽前实时公示余量与动态有效概率；若发生 R4 退货回补（`0 → 1`），该档自动重新入池，杜绝死库存。
  - 显式提供 `POST /api/activity/status`（`OPEN` / `STOPPED`），由运营决定何时收尾停盘。
  - 代码与仿真脚本 `cmd/sim` 依然完整兼容 `A / B / C` 三种策略参数，用于第 4 节对照实验。

## 4. 可写入《AI 使用说明》的真实修正素材（持续追加）
1. **单库共享事务方案纠偏**：AI 最初沿用原项目单库 `sql.Tx` 思路，会导致跨服务数据耦合，且系统异常回滚时会直接吞掉扣分/退分流水，无法满足 R4 与四方对账。→ 改为 4 个物理隔离 `.db` + Saga 补偿退分。
2. **R5 策略与“退货死库存”盲区纠偏**：AI 一度建议采用“单档 B + 全空自动 C 封盘 / 永久降级”，我提出两个反例：① R4 主动退货会让 `stock` 从 `0 → 1`，永久降级会造成死库存；② 自动封盘伤害 IP 冲动消费体验。→ 改为可逆实时奖池（默认透明版 B）+ 运营显式停盘接口 + 积分商城尾货预留。
3. **代码可读性与单文件臃肿问题（`main.go` 400 行）**：AI 最初把启动配置、CORS、全部 API 路由、所有 Handler 以及卡方统计计算全部塞进了 `cmd/server/main.go`（约 400 行），虽然能跑通但严重影响人类阅读与后期维护。我主动要求按业务领域拆分为 `internal/api/{router,member,lottery,admin}.go`，将 `main.go` 精简至 56 行，每个文件控制在可读范围内。
4. **`internal/lottery/service.go` 过长且 SQL 与业务编排混杂**：AI 把类型定义、建表/CRUD SQL、策略 A/B/C 抽奖编排和 Saga 补偿全堆进了一个约 600 行的 `service.go`。我发现后要求拆分为 `types.go`（模型与常量）、`repo.go`（纯 SQL 读写）、`draw.go`（抽奖与退款编排）、`service.go`（服务装配与池状态），每个文件控制在 200 行左右，职责一目了然。
5. （待继续记录真实发现的 Bug / 改进点）

## 5. 个人学习洞察：为什么“关键保证要交给数据库引擎”
- **推导起点**：精读 [`internal/inventory/service.go`](internal/inventory/service.go#L199-L235) 中的 `Deduct` 本地短事务（`tx, err := s.db.BeginTx(ctx, nil)`）时，注意到扣库存没有先在 Go 里 `if stock > 0`，而是直接写了一条带条件的 `UPDATE`。
- **追问链路**：
  1. “判断 `stock > 0` 和减 `1` 是在同一条 SQL 里原子完成的”是什么意思？ → 拆成 `SELECT` + `if` + `UPDATE` 两条操作时，中间存在时间缝隙，两个并发请求可以同时读到 `stock = 1` 并双双扣减造成超卖（`-1`）。
  2. “原子 SQL”本质就是把检查和扣减压成同一句 `UPDATE ... WHERE stock > 0`，让 SQLite 自己锁行一口气做完，再通过 `RowsAffected() == 1` 判断是否抢占成功。
  3. 进一步联系到平时熟悉的 **SQL 参数占位符 `?`（防注入）**，提炼出统一的工程哲学：**把底线安全交给数据库原生能力担保，而不是用 Go 应用代码土法手搓。**
- **三类对照（答辩金句素材）**：
  - **防超卖 / 并发原子性**：不用 Go `if stock > 0` → 交给 `UPDATE ... WHERE stock > 0`
  - **防 SQL 注入**：不用字符串拼接 → 交给 `?` 参数占位符（代码与数据分离）
  - **防重复送分 / 重复扣减（幂等）**：不用先 `SELECT` 查重 → 交给 `biz_no UNIQUE` 约束 + `RowsAffected` 状态锁
