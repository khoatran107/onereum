# Onereum

Blockchain permissioned chạy bằng các process Go riêng trên localhost.
Validator set cố định, `n = 3f + 1`; mặc định `n=10`, `f=3`, quorum `7`.

```text
UI/bulk client --JSON-RPC--> mempool RAM
                                 |
                     GossipSub: TX, vote, header
                     gRPC bi-stream: block body
                                 |
                  PREVOTE -> PRECOMMIT -> LevelDB
```

Node không tự tạo transaction hay block rỗng. Execution và consensus chạy trong
cùng process vì mạng không có staking.

Yêu cầu: Python 3.9+ với `pip install cryptography`, Go theo `go.mod` (Go cục bộ
cũ hơn thì đặt `GOTOOLCHAIN=auto`), Docker nếu dùng Grafana.

## Chạy mạng

```text
python tests/run.py --config-dir config/template   # chạy cả validator set (config có sẵn)
python tests/run.py --config-dir config/template --node 0   # hoặc từng node, mỗi node một terminal
python tests/run.py --init demo --f 3              # tạo mạng mới config/demo với key mới
python tests/run.py --help                         # mọi tùy chọn, gồm giới hạn mempool khi --init
```

- `config/<test>/`: `network.json`, `node-*.json`, key test.
- `local-runs/<test>/`: LevelDB, log, output. Xóa thoải mái; không dùng lại `OutputDir` cũ.
- Port: gRPC `29000..`, GossipSub `30000..`, HTTP (JSON-RPC, `/metrics`, ...) `31000..`.

Nếu một node bị kill, `run.py` in cảnh báo và để các node còn lại tiếp tục chạy.

## Chạy toàn bộ test

```text
python tests/run_tests.py --race --output local-runs/suite-1
```

Suite chạy lần lượt, dừng ở bước lỗi đầu tiên:

1. `gofmt` phải sạch.
2. `go test ./...` (có `--race` thì bật race detector).
3. `go vet ./...`.
4. `tests/test_vectors.py`: client Python ký ra đúng byte như Go.
5. Mọi file `tests/scenarios/t*.py` (T1, T8), mỗi file khởi động 10 process thật.

Mất khoảng 2 phút. `--output` phải là thư mục **chưa tồn tại**; bỏ qua thì tự
tạo `local-runs/suite-<thời gian>`. Thư mục này chứa `go-test.jsonl`,
`go-vet.log`, `<kịch bản>.log` và `summary.json` (PASS/FAIL từng phần).

Kịch bản dùng port cố định: không chạy hai suite/kịch bản cùng lúc và tắt mọi
cluster đang chạy tay trước.

Chạy lẻ:

```text
gofmt -l src && go vet ./... && go test ./... -count=1
python tests/test_vectors.py
python tests/scenarios/t1_normal.py
```

## Gửi transaction

**Web client** (`tests/client_web/`, static, node không serve UI). Dùng bản đã deploy tại
<https://lab01-kappa.vercel.app/>, hoặc chạy cục bộ:

```bash
python3 -m http.server 8080 --directory tests/client_web   # mở http://localhost:8080/
```

Nhập **Node URL** (ví dụ `http://127.0.0.1:31009`),
rồi chỉ cần nhập `Key` và `Value`. Browser tự tạo ví Ed25519 test-only, lấy nonce,
ký và gửi JSON-RPC; private key không rời browser. **Xem key-value state** hiển
thị state và nonce đã commit trên node đang chọn.

Deploy lên Vercel: `vercel --cwd tests/client_web --prod` (hoặc Root Directory `tests/client_web`,
preset **Other**, không build command). Để máy khác trong LAN gọi node, đặt
`"AdminAddress": "0.0.0.0:31000"`, nhập IP LAN thật (không phải `0.0.0.0`) vào
client, mở port trên firewall và cho phép quyền **Local Network** khi browser hỏi.

**Script client:** viết transaction trong `main()` của `tests/client_py/client.py`:

```text
NODE_URL=http://127.0.0.1:31009 python tests/client_py/client.py
```

Ví lưu ở `tests/client_py/wallets/<tên>.hex` (gitignore).

## Monitoring

API HTTP của mỗi node: `/status`, `/state`, `/mempool`, `/ledger`, `/metrics`;
JSON-RPC tại `POST /rpc` (state: `lab_state`).

Grafana, khi validator đang chạy:

```text
python tests/prepare_monitoring.py --config-dir config/template
docker compose -f logs/monitoring/docker-compose.yml up -d
```

Mở `http://127.0.0.1:3000` (`admin / onereum`). Đổi testcase thì chạy lại
`prepare_monitoring.py` rồi `docker compose ... restart prometheus`. Tắt bằng
`docker compose ... down`.

Khi panel báo `No data`:

- Metric: xem `http://127.0.0.1:9090/targets`, node phải `UP`.
- Log: Alloy đọc toàn bộ `local-runs/`; log trace rất lớn (T1 ~660 MB) nên lần
  đầu mất vài phút. Nếu vẫn thiếu, đọc lại từ đầu bằng
  `docker compose -f logs/monitoring/docker-compose.yml up -d --force-recreate loki alloy`,
  và xóa các `local-runs/<tên>` không cần.

Bảng **Validator events** lọc bằng biểu tượng phễu trên cột Node, Event, Height,
Round. Event tầng mạng (receive/send/gossip) và reject trùng lặp vô hại được ẩn.

## Config node

Ví dụ `config/template/node-00.json`:

```json
{
  "NodeID": 0,
  "NetworkFile": "network.json",
  "OutputDir": "../../local-runs/template/node-00",
  "AdminAddress": "0.0.0.0:31000",
  "SendGapMS": 1
}
```

| Field | Default | Nơi đặt | Ý nghĩa |
|---|---:|---|---|
| `SendGapMS` | `1` | node | Giới hạn outbound |
| `RetryMS` | `400` | node | Chu kỳ phát lại |
| `Trace` | `false` | node | Log network chi tiết |
| `ConsoleLog` | `false` | node | In event log ra terminal |
| `Recover` | `false` | node | Replay ledger khi khởi động (xem Full sync) |
| `BaseTimeoutMS` | `2000` | network | Timeout cơ sở, tăng theo round |
| `MaxBlockTXs` | `128` | network | Transaction tối đa mỗi block |
| `MaxBlockBytes` | `4177920` | network | Kích thước body tối đa |
| `MinBlockTXs` | `3` | network | Tạo block ngay khi đủ transaction thực thi được |
| `BlockMaxWaitMS` | `2000` | network | Chưa đủ thì tạo block sau thời gian này |
| `MempoolTTLMS` | `60000` | network | Xóa transaction chưa commit |
| `AccountSlots` / `AccountQueue` | `16` / `64` | network | Slot và queue của mỗi account |
| `GlobalSlots` / `GlobalQueue` | `1024` / `256` | network | Slot và queue toàn mempool |

## Kịch bản end-to-end

Mỗi file trong `tests/scenarios/` chạy không cần tham số và in `ok`/`FAIL` từng
kiểm tra, cuối cùng `RESULT <tên>: PASS|FAIL`. Phần chung do
`harness.scenario()` làm:

1. Tạo `config/<tên>` nếu chưa có (10 node, `f = 3`, `Trace` bật), chạy 10 process.
2. Gửi `count` transaction (mặc định 30, T1 dùng 300) vào node 9.
3. Chờ mọi node finalize đủ.
4. `check_agreement`: cùng chain, cùng state root, không `(sender, nonce)` nào áp dụng hai lần.
5. Gọi `checks(net)` riêng của kịch bản.

| File | Kịch bản | Kết quả bắt buộc |
|---|---|---|
| `t1_normal.py` | Chạy bình thường | Mọi node cùng chain và state root |
| `t8_same_seed.py` | Cùng key và transaction đã ký, chạy hai lần | Cùng transaction đã finalize và cùng state root |

Output ở `local-runs/<tên>`, tự xóa trước mỗi lần chạy. Log hai lần chạy T8
không giống từng byte (có timestamp), nên T8 so transaction và state root.

Hàm trong `harness.py`:

| Hàm | Dùng để |
|---|---|
| `scenario(name, network=, count=, timeout=, checks=)` | Chạy một lần, in `RESULT`, thoát |
| `run(...)` | Như `scenario` nhưng trả `(state_root, txs)` (T8) |
| `check(điều_kiện, mô_tả)` | Một dòng `ok`/`FAIL` |
| `net.count(event, nodes=)`, `net.reasons()`, `net.events(n)` | Đọc `events.jsonl` |
| `net.status(n)`, `net.ledger(n)`, `net.transactions(n)` | Đọc HTTP admin |

`network=` (mặc định `{"BaseTimeoutMS": 1000}`) chỉ có tác dụng khi
`config/<tên>` **chưa tồn tại**. Sau đó JSON trong thư mục là nguồn duy nhất;
muốn đổi thì sửa JSON hoặc xóa thư mục để sinh lại (key mới).

Để thêm kịch bản, tạo `tests/scenarios/tN_<tên>.py` gọi `scenario(...)`;
`run_tests.py` tự nhận mọi `t*.py`. Commit `config/<tên>/` sinh ra ở lần đầu để
các lần sau dùng cùng key.

### Validator Byzantine

Binary của node không chứa code tấn công. Validator độc hại chỉ tồn tại trong
`src/realnet/adversary_test.go`: `TestByzantinePeersCannotBreakAgreement` chạy 10
node qua socket thật, với tối đa `f = 3` node im lặng, ký sai, lặp transaction
trong block hoặc ký hai vote xung đột. Các node còn lại phải từ chối, log lý do
và finalize cùng một block.

## Dữ liệu và full sync

Mỗi node lưu finalized block trong `ledger.db/` (LevelDB) và log trong
`events.jsonl`. Mempool chỉ nằm trong RAM; state được dựng lại từ block.

Đặt `"Recover": true` để node replay `ledger.db` khi khởi động: mỗi block `1..H`
được kiểm tra lại header, quorum PRECOMMIT, chữ ký transaction và `StateRoot`,
rồi node vào consensus ở height `H+1`. Block sai trên đĩa làm node dừng. Block
còn thiếu được kéo từ peer. Không bật `Recover` thì node từ chối chạy khi thư mục
output đã có dữ liệu. Dùng `run.py --node N` để restart riêng một node.

Giới hạn: vote/lock của height đang dở chưa được lưu, nên node vừa restart có thể
ký vote khác trước đó (tính như Byzantine fault). Chỉ restart tối đa `f` node cùng
lúc. Node bị kill cứng thì xóa `running.lock` trong thư mục output trước khi chạy lại.

## Canonical encoding

Byte của TX, HEADER, VOTE, BODY, PROPOSAL, TRANSPORT và state root được khóa bằng
golden vector `src/crypto/testdata/vectors.json`. Chỉ sinh lại khi cố ý đổi format
(mọi config/key cũ sẽ mất hiệu lực):

```text
go test ./src/crypto -run TestGoldenVectors -update
```

## Thư mục

| Thư mục | Trách nhiệm |
|---|---|
| `config` | Config testcase và test key |
| `local-runs` | Binary, ledger, log và output tạm |
| `src/crypto`, `src/types` | Ed25519, SHA-256, canonical encoding |
| `src/state`, `src/block` | Ownership, nonce, execution, Merkle root |
| `src/mempool`, `src/ledger` | RAM mempool và LevelDB ledger |
| `src/consensus` | Propose, PREVOTE, PRECOMMIT, finality |
| `src/runtime` | Node runtime độc lập IO |
| `src/realnet` | GossipSub, gRPC stream, JSON-RPC/admin HTTP, event log |
| `tests` | Launcher `run.py`, suite `run_tests.py`, kịch bản end-to-end, thư viện client `client_lib.py`, script client `client_py/`, web client `client_web/` |
| `logs` | Log runtime và bộ Grafana/Prometheus/Loki/Alloy |
