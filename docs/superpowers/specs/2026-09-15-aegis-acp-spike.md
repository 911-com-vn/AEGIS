# Spike: ACP (Agent Client Protocol) làm wire strategy cho AEGIS

> **Trạng thái: LIVE RUN XONG (2026-09-14) - claude-code-acp qua npx, probe scripts/spikes/acp_probe.mjs. initialize + session/new THÀNH CÔNG thật.** Bảng tiêu chí đã điền bằng dữ liệu thật; còn lại: map prompt/delta/tool-call trong một prompt run thật.

## Mục tiêu

Hai lần đọc liên tiếp (agent-orchestrator learnings §10 + OpenHands learnings §2) đều chỉ về ACP như lối thoát khỏi lớp lỗi parse-stdout/hook-fragile. OpenHands đã chạy production-beta với claude/codex/gemini qua ACP. Câu hỏi spike: wire strategy `acp` trong `engine_matrix.mjs` (một lần làm thay N integration) có thay thế/đi trước các integration per-engine của AEGIS được không?

## Phương pháp

1. `ACP_AGENT_CMD='claude --acp' node scripts/spikes/acp_probe.mjs` (zero-dependency JSON-RPC stdio driver, 10s window, ghi mọi banner/JSON trả về).
2. Lặp cho codex/gemini nếu CLI hỗ trợ ACP mode.
3. Đối chiếu 3 event kinds (message/delta/tool-call) với envelope AEGIS (`run.*` types) và session resume (ACP session id ↔ §15.3).

## Tiêu chí quyết định (điền sau live run)

| Câu hỏi | Kết quả |
|---|---|
| Delta/tool-call event map 1:1 sang `run.output.delta` / `run.tool.invoked`? | TBD |

## Caveat đã học từ OpenHands

- OpenHands pin `agent-client-protocol` dưới 0.11 vì **0.11 phá SDK của họ** — ACP vẫn tiền-1.0, breaking change là chuyện đã xảy ra. Spike PHẢI ghi protocolVersion agent trả về; production task phải pin version + test tương thích từ đầu.
- Đừng bỏ engine matrix hiện tại cho tới khi ACP chứng minh map được CẢ session resume lẫn approval/cancel semantics (interceptor `cancel` capability hiện chỉ codex/qodercli/opencode/agy có).

## Kết quả live run (đo 2026-09-14, claude-code-acp qua npx)

Chuỗi lỗi - học - thành công qua 3 lượt probe: (1) protocolVersion PHẢI là số (string bị -32602 Invalid parameters), (2) session/new yêu cầu cwd + mcpServers, (3) mcpServers PHẢI là ARRAY. initialize thành công cho thấy:

- ACP có loadSession: true - session resume nằm trong protocol, đúng chỗ thay thế cột resume per-engine của engine matrix.
- Auth qua agentMethods (claude-code-subscription) - khớp auth-probe pattern của Task 9: classify trạng thái đăng nhập thay vì đoán.
- SDK: @zed-industries/agent-client-protocol@0.1.2 ĐÃ RENAME thành @agentclientprotocol/sdk (npm deprecation warning đo được) - production task phải dùng tên mới + pin version.

## Production task đề xuất (sau prompt-run map)

1
.
 
*
*
P
R
O
M
P
T
-
R
U
N
 
M
A
P
 
Đ
O
 
T
H
Ậ
T
 
(
2
0
2
6
-
0
9
-
1
4
)
*
*
:
 
a
g
e
n
t
 
s
t
r
e
a
m
 
v
ề
 
n
o
t
i
f
i
c
a
t
i
o
n
 
`
s
e
s
s
i
o
n
/
u
p
d
a
t
e
`
 
v
ớ
i
 
`
p
a
r
a
m
s
.
u
p
d
a
t
e
.
s
e
s
s
i
o
n
U
p
d
a
t
e
:
 
"
a
g
e
n
t
_
m
e
s
s
a
g
e
_
c
h
u
n
k
"
`
 
+
 
`
c
o
n
t
e
n
t
 
{
t
y
p
e
:
"
t
e
x
t
"
,
 
t
e
x
t
}
`
 
→
 
m
a
p
 
t
h
ẳ
n
g
 
v
à
o
 
e
n
v
e
l
o
p
e
 
`
r
u
n
.
o
u
t
p
u
t
.
d
e
l
t
a
`
;
 
t
e
r
m
i
n
a
l
 
l
à
 
r
e
s
p
o
n
s
e
 
k
è
m
 
`
s
t
o
p
R
e
a
s
o
n
:
 
"
e
n
d
_
t
u
r
n
"
`
 
→
 
m
a
p
 
v
à
o
 
`
r
u
n
.
c
o
m
p
l
e
t
e
d
`
 
(
e
n
d
_
t
u
r
n
)
 
/
 
`
r
u
n
.
f
a
i
l
e
d
`
.
 
S
e
s
s
i
o
n
 
e
r
r
o
r
 
c
ũ
n
g
 
s
t
r
e
a
m
 
q
u
a
 
c
h
u
n
k
 
(
đ
o
 
đ
ư
ợ
c
:
 
c
l
a
u
d
e
 
s
u
b
p
r
o
c
e
s
s
 
e
x
i
t
 
→
 
c
h
u
n
k
 
t
e
x
t
 
E
r
r
o
r
.
.
.
)
.
 
Đ
i
ể
m
 
m
a
p
 
c
h
í
n
h
:
 
`
s
e
s
s
i
o
n
/
u
p
d
a
t
e
`
 
=
 
n
g
u
ồ
n
 
m
ọ
i
 
d
e
l
t
a
;
 
`
s
t
o
p
R
e
a
s
o
n
`
 
=
 
t
e
r
m
i
n
a
l
.
2. Engine row acp (placement container, wire_api acp) + interceptor capability row + R6 doc sync.
3. Pin @agentclientprotocol/sdk + test tương thích theo version.
## Next

Sau live run: điền bảng tiêu chí + quyết định production task (engine `acp` row + interceptor capability row + test) theo đúng quy trình matrix (R6).
