# 并发 `curl` 现场演示命令（复制即用）

> 直接复制粘贴到 **Git Bash / Debian** 终端运行，零循环、一眼看懂。
> 每行末尾的 `&` 表示“丢进后台同时发出”，最后的 `wait` 表示“等 5 条全部返回”。

## 演示 1：5 条一模一样的 `curl` 同时并发抽奖
假设会员 ID 为 `1`（余额 1000 分），5 条同时打过去 → 无 `SQLITE_BUSY`、无余额扣漏，扣完刚好剩 **500 分**：

```bash
curl -s -X POST http://127.0.0.1:8080/api/lottery/draw -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/draw -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/draw -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/draw -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/draw -H "Content-Type: application/json" -d '{"member_id":1}' &
wait
```

## 演示 2（最震撼）：5 条一模一样的 `curl` 同时疯狂退同一单（R4 幂等）
把 `ORDxxxxxx` 换成刚抽到的实物中奖单号 → **只有 1 条成功退分回补库存**，另外 4 条全部被原子状态锁拦下：

```bash
curl -s -X POST http://127.0.0.1:8080/api/lottery/orders/ORDxxxxxx/refund -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/orders/ORDxxxxxx/refund -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/orders/ORDxxxxxx/refund -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/orders/ORDxxxxxx/refund -H "Content-Type: application/json" -d '{"member_id":1}' &
curl -s -X POST http://127.0.0.1:8080/api/lottery/orders/ORDxxxxxx/refund -H "Content-Type: application/json" -d '{"member_id":1}' &
wait
```

## 最后核对四方总账
```bash
curl -s http://127.0.0.1:8080/api/admin/reconcile
```
看到 `"ok":true` 即表示 5 条守恒不变量全部平衡！
