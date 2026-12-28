# ModelTurnstile

ModelTurnstile is a small Go server that sits in front of [Ollama](https://ollama.com) so another computer can use its models safely.

Ollama's own API has no accounts, no tokens and no limits. Putting it on a network means anyone who can reach it can use it, delete its models or keep the graphics card busy. ModelTurnstile leaves Ollama where only its own computer can reach it, and lets chosen callers do two things: list the models and run a prompt.

I wrote it for [DraftGate](../../../draftgate), which plans code changes with two large models that don't fit on one graphics card. It works with anything that speaks Ollama's API.

```
DraftGate's computer                 The computer with the coding model

 +-----------+     token, port 8081     +----------------+  localhost  +--------+
 | DraftGate | -----------------------> | ModelTurnstile | ----------> | Ollama |
 +-----------+                          +----------------+             +--------+
```

## What it checks

- The caller's address, against a list. It uses the address of the actual connection and ignores headers such as `X-Forwarded-For`, because a caller can write anything in those.
- A bearer token, compared in constant time.
- The model, if you set a list of allowed ones.
- The size of the request and of the answer.
- Whether the model is free. It runs one prompt at a time and answers `429` to anyone else, so two large prompts can't run the graphics card out of memory.

The request is read and checked before it takes the one free slot, so a slow upload can't block everyone else. If the caller hangs up, Ollama stops working on the prompt. When the server is told to stop, it gives the current answer two minutes to finish. Pressing Ctrl+C a second time stops it at once.

It logs one line for each request. Prompts and answers never go in the log.

## Run it

You need [Go](https://go.dev/dl/) 1.24 or newer, and Ollama with a model on the same computer.

```
go run ./cmd/modelturnstile
```

With no settings, only this computer can use it, on port 8081:

```
curl http://127.0.0.1:8081/readyz
curl http://127.0.0.1:8081/api/tags
curl http://127.0.0.1:8081/api/generate -d '{"model": "qwen3-coder:30b-a3b-q4_K_M", "prompt": "Say hello"}'
```

In Windows PowerShell, type `curl.exe` instead of `curl`. It also drops the quotes in that last line, so save the part between the single quotes as `hello.json` and send it with `-d "@hello.json"`.

### Let another computer in

Listen on the network, name the other computer's address and set a token. A long random one is best, for example from `openssl rand -hex 32`.

On Linux or macOS:

```bash
export MODELTURNSTILE_LISTEN_ADDR=0.0.0.0:8081
export MODELTURNSTILE_ALLOWED_CLIENTS=127.0.0.1,192.0.2.10
export MODELTURNSTILE_BEARER_TOKEN=paste-the-token-here
go run ./cmd/modelturnstile
```

On Windows, in PowerShell:

```powershell
$env:MODELTURNSTILE_LISTEN_ADDR = "0.0.0.0:8081"
$env:MODELTURNSTILE_ALLOWED_CLIENTS = "127.0.0.1,192.0.2.10"
$env:MODELTURNSTILE_BEARER_TOKEN = "paste-the-token-here"
go run ./cmd/modelturnstile
```

Windows also blocks the port until you allow it. In PowerShell as an administrator, this opens it to that one address on private networks:

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\add-windows-firewall-rule.ps1 -ClientAddress 192.0.2.10
```

ModelTurnstile speaks plain HTTP, so use it on a network you trust or put HTTPS in front of it.

### Connect DraftGate

On DraftGate's computer:

```
DRAFTGATE_CODER_URL=http://192.0.2.20:8081
DRAFTGATE_CODER_TOKEN=paste-the-token-here
```

## API

| Request | What it does |
|---|---|
| `POST /api/generate` | Same as Ollama's, except the answer always comes in one piece. `stream` is turned off, and every other field is passed on as it is. |
| `GET /api/tags` | Ollama's list of installed models, minus any that aren't allowed |
| `GET /healthz` | Says this server is running |
| `GET /readyz` | Says Ollama is answering too |

Errors are JSON, such as `{"error": "the model is busy with another request"}`.

## Settings

| Setting | Default | What it does |
|---|---|---|
| `MODELTURNSTILE_LISTEN_ADDR` | `127.0.0.1:8081` | Address and port to listen on |
| `MODELTURNSTILE_ALLOWED_CLIENTS` | this computer | Addresses or ranges that may connect, such as `192.0.2.10,198.51.100.0/24` |
| `MODELTURNSTILE_BEARER_TOKEN` | not set | Token callers have to send |
| `MODELTURNSTILE_ALLOWED_MODELS` | every model | Models callers may use, separated by commas |
| `MODELTURNSTILE_MAX_REQUEST_BYTES` | `4194304` | Biggest request, 4 MiB |
| `MODELTURNSTILE_MAX_RESPONSE_BYTES` | `16777216` | Biggest answer, 16 MiB |
| `MODELTURNSTILE_OLLAMA_TIMEOUT` | `30m` | Longest time to wait for an answer |
| `MODELTURNSTILE_SHUTDOWN_TIMEOUT` | `2m` | How long to let the current answer finish when stopping |
| `OLLAMA_BASE_URL` | `http://127.0.0.1:11434` | Where Ollama is |

A wrong setting stops the server from starting, and the error names every setting that needs fixing.

## Tests

```
go test ./...
```

They run against a stand-in for Ollama, so nothing needs to be installed. There are no dependencies outside Go's standard library.

## Licence

[MIT](LICENSE).
