# 架构精读与思考链记录（我的真实排查/理解路径）

> 这份记录还原了我从 `main.go` 入口一路下钻到 SQLite 原子锁的真实思考过程，方便面试前按自己的脉络复习，不用死背八股。

---

## 第一站：入口与托管模式（`main.go` → `router.go`）
1. **从最核心请求倒推架构**：以「点击抽一发 `POST /api/lottery/draw`」为线索串起全链路：
   `App.jsx` → `internal/api/router.go` → `internal/api/lottery.go` → `internal/lottery/draw.go` → 分别调用 `member` / `points` / `inventory`（各自独占 `.db`）。
2. **厘清命名与概念**：
   - `member`（会员服务）/ `points`（权益服务）/ `inventory`（库存中心）/ `lottery`（营销玩法服务）；
   - `draw` = 抽奖（`draw_orders` 抽奖订单、`draw_cost` 单次消耗）；
   - `Server`（`internal/api`，管 HTTP/JSON/状态码）vs `Service`（业务领域，只管规则与数据，不碰 Gin）；
   - Go 里没有 `class`，绑在结构体上的函数叫**方法（Method）**，`*member.Service` 是**结构体指针类型**，用来做依赖注入。
3. **理解前后端端口与 SPA 托管（对比自己以前的 `salon-management`）**：
   - `5173`（Vite 热更新）和 `8080`（Go API）**只在本地开发调试时分离**，所以加了 CORS 头；
   - 上线 Debian 时只有 `8080` 一个端口：`-web-dist ./web/dist` 相当于以前的 `./static/`；
   - `r.NoRoute` 把所有非 `/api`、非 `/assets` 的页面访问统一递出 `index.html`，具体显示什么视图由 **React 自己决定分发**。

---

## 第二站：主动挑刺与重构（发现 `lottery/service.go` 臃肿）
- 读代码时发现 AI 生成的 `internal/lottery/service.go` 接近 600–700 行，**SQL 操作、类型定义、策略编排全混在一起**，不符合“函数短、文件可读（~200 行内）”的规范。
- 主动要求拆分成 4 个职责清晰的小文件：
  - `types.go`（常量、错误、结构体、`DefaultPrizes()`）
  - `repo.go`（纯 SQLite 建表、初始化与读写 SQL）
  - `draw.go`（`PickPrize`、策略 A/B/C、Saga 补偿、主动退款）
  - `service.go`（装配、注册赠分、实时奖池状态、重置库）
- *顺便收获第 4 条真实的 AI 纠偏案例（提交物 #5）。*

---

## 第三站：精读核心抽奖与策略 B（`internal/lottery/draw.go`）
1. **定位默认策略**：在 `repo.go` 的 `seedIfEmpty` 里初始化 `activity_config` 时写入 `strategy = StrategyB`（`"B"`）、`status = "OPEN"`、`draw_cost = 100`。
2. **理解 `PickPrize`**：用万分比整数权重拼成区间 `[100, 500, 2000, 7400]`，零浮点数误差；策略 B 只需过滤出有库存的档位传进同一个函数，自动完成重归一化。
3. **追问策略 B 的 5 次重试循环 + `excluded` 黑名单**：
   - 因为 `s.inv.GetMap()`（查余量）和 `s.inv.Deduct()`（扣库存）是两次独立调用；
   - 并发下可能“查的时候还剩 1 个，扣的时候被别人抢空（`ErrOutOfStock`）”；
   - 把抢输的档位放进 `excluded` 排除掉再重抽，既绝不超卖，也不让用户白亏一次抽奖机会。
4. **追问 `s.inv.Deduct(ctx, cand.PrizeID, "DEDUCT_"+orderNo, "抽奖中奖扣减")`**：
   - `bizNo = "DEDUCT_" + orderNo` 是写进 `stock_ledgers.biz_no`（`UNIQUE`）的幂等唯一单号；
   - 返回值 `_, _, err` 忽略了剩余库存和“是否幂等重复”，只关注成败与故障类型。

---

## 第四站：一路挖到底层本质（`internal/inventory/service.go` #L199）
1. **切入点**：看到 `internal/inventory/service.go` 第 199 行 `tx, err := s.db.BeginTx(ctx, nil)` 开启本地短事务 + `defer tx.Rollback()`。
2. **追问“原子完成”是什么意思**：
   - 对比错误写法（`SELECT stock` → Go 里 `if stock > 0` → `UPDATE stock - 1`）：判断和扣减之间有时间缝隙，并发请求会同时通过 `if` 导致库存变成 `-1`（超卖）。
   - 正确写法（一条原子 SQL）：
     ```sql
     UPDATE prize_stocks SET stock = stock - 1, updated_at = ?
     WHERE prize_id = ? AND stock > 0
     ```
     由 SQLite 自己锁行一口气做完检查和扣减，再靠 `RowsAffected() == 1` 判断是否抢到；若为 `0`，触发 `defer tx.Rollback()` 连带撤销前面刚插入的流水记录。
3. **自己悟出的底层共通点（类比 SQL 占位符 `?`）**：
   - **核心结论**：**底线安全必须交给数据库引擎原生能力担保，而不是用 Go 代码土法手搓。**
     - 防超卖 / 并发原子性 → `UPDATE ... WHERE stock > 0`（而非 Go `if`）
     - 防 SQL 注入 → `?` 参数占位符（而非字符串拼接）
     - 防重复送分 / 重复扣减（幂等） → `biz_no UNIQUE` 约束 + `RowsAffected` 状态锁（而非先 `SELECT` 查重）
