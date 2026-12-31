# AI Gateway Service

The AI Gateway (`aigateway`, powered by LiteLLM Proxy) provides a unified, centralized inference proxy and protocol translator for the NAL infrastructure. It bridges downstream applications (such as Open WebUI in `services/llm` and local developer tooling) with bare-metal ML inference engines (such as oMLX running on Atlas; see [`daemons/omlx`](../../daemons/omlx/README.md)).

## Highlights

- **Dual Protocol Support**: Native OpenAI (`/v1/chat/completions`) and Anthropic (`/v1/messages`) compatibility with tool/function calling support.
- **Dynamic Routing**: Routes model requests through environment-driven base URLs (`os.environ/ATLAS_API_BASE`) with wildcard fallback (`*`).
- **SSO & RBAC**: Strict Authentik Generic OIDC SSO enforcement for the AI Gateway Admin UI with automatic redirection and all password/environment logins disabled.
- **Database Persistence**: Stores keys, team permissions, model metadata, and usage tracking in PostgreSQL (`services/db`).
- **Local Isolation**: Port `4000` is bound locally to `127.0.0.1` and exposed to the internal Docker network `nginx_network` at `172.22.0.14`.
- **Unified MCP Gateway**: Aggregates internal MCP servers under `/mcp` and server-scoped `/<alias>/mcp` (such as `/marker/mcp`) using the same LiteLLM virtual API keys and per-key `mcp_access_groups` permissions.
- **PDF workflows**: `atlas-llm-mcp` reuses `aigateway.jaewook.dev` and the user's LiteLLM virtual key for both LLM inference (`/v1`) and PDF conversion (`/marker/mcp`), backed by the [Marker MCP service](../marker-mcp/README.md) on Axis and the [Atlas runner](../../daemons/marker-runner).

---

## 1. Prerequisites & Database Initialization

AI Gateway requires PostgreSQL database credentials (`LITELLM_DB_USER`, `LITELLM_DB_PASS`, `LITELLM_DB_NAME`).

### Fresh PostgreSQL Deployment
If initializing `services/db` from scratch, PostgreSQL will automatically execute `services/db/init/50-litellm.sh` upon first container startup.

### Existing PostgreSQL Data Volume
If the PostgreSQL container is already running with an existing data volume, execute the provisioning script directly from the host (it automatically loads `services/db/.env` and connects to the running container):

```bash
# Execute initialization script directly from the host
./services/db/init/50-litellm.sh
```

Alternatively, run it inside the container:
```bash
docker exec -i postgresql /docker-entrypoint-initdb.d/50-litellm.sh
```

Alternatively, run the SQL commands directly via `psql`:

```bash
docker exec -it postgres psql -U postgres -c "CREATE USER litellm WITH PASSWORD 'your_password';"
docker exec -it postgres psql -U postgres -c "CREATE DATABASE litellm OWNER litellm;"
```

---

## 2. Configuration & Environment

Copy the example environment file:
```bash
cp .env.example .env
```

Key configuration variables:
| Variable | Description | Default |
| --- | --- | --- |
| `ATLAS_HOST` | Host IP address of the Atlas inference server | `192.168.0.100` |
| `LITELLM_MASTER_KEY` | Admin master key for key management and AI Gateway dashboard | `sk-master-change-me` |
| `LITELLM_SALT_KEY` | Key salt for database token hashing | `salt-change-me` |
| `LITELLM_DB_USER` | PostgreSQL user | `litellm` |
| `LITELLM_DB_PASS` | PostgreSQL password | `litellm_pass` |
| `LITELLM_DB_NAME` | PostgreSQL database | `litellm` |
| `GENERIC_CLIENT_ID` | Authentik OIDC OAuth Client ID | `ai-gateway` |
| `GENERIC_CLIENT_SECRET` | Authentik OIDC OAuth Client Secret | - |
| `GENERIC_AUTHORIZATION_ENDPOINT` | Authentik OIDC Authorization Endpoint | `https://auth.jaewook.dev/application/o/authorize/` |
| `GENERIC_TOKEN_ENDPOINT` | Authentik OIDC Token Endpoint | `https://auth.jaewook.dev/application/o/token/` |
| `GENERIC_USERINFO_ENDPOINT` | Authentik OIDC UserInfo Endpoint | `https://auth.jaewook.dev/application/o/userinfo/` |
| `MARKER_MCP_TOKEN` | Internal bearer token shared with `services/marker-mcp` on `nginx_network` (min 32 chars) | `marker-internal-token-change-me-32chars` |
| `PROXY_BASE_URL` | Public base URL of AI Gateway | `https://aigateway.jaewook.dev` |

---

## 3. Deployment

Start the AI Gateway service:

```bash
docker compose up -d
```

Check healthcheck status:
```bash
docker compose ps
# Inspect container healthiness endpoint
curl -f http://127.0.0.1:4000/health/liveliness
```

---

## 4. Key Bootstrapping

Downstream services (e.g. Open WebUI) use service tokens to communicate with the Gateway. Use `bootstrap-keys.sh` to generate the pre-configured Open WebUI key (`sk-openwebui-service`):

```bash
# Dry run verification
./scripts/bootstrap-keys.sh --dry-run

# Live key bootstrap
./scripts/bootstrap-keys.sh --gateway-url http://127.0.0.1:4000 --master-key "<LITELLM_MASTER_KEY>"
```

---

## 5. Gateway Verification

Run `verify-gateway.sh` to validate the gateway protocols, authentication boundaries, and tool definitions:

```bash
# Offline syntax & schema check
./scripts/verify-gateway.sh --dry-run

# Live end-to-end verification
./scripts/verify-gateway.sh --gateway-url http://127.0.0.1:4000 --api-key "<API_KEY>"
```

Checks performed:
1. `test_unauthorized`: Verifies that unauthorized requests receive `HTTP 401 Unauthorized`.
2. `test_openai_completion`: Validates `/v1/chat/completions` API responses.
3. `test_anthropic_messages`: Validates `/v1/messages` protocol translation.
4. `test_tool_definitions`: Validates OpenAI and Anthropic tool calling schemas and live execution.

---

## 6. 새 AI 모델 추가하기 (PR 머지 자동 배포 워크플로우)

목표: 원하는 로컬 MLX 모델을 [`aigateway.jaewook.dev`](https://aigateway.jaewook.dev/)의 Models 목록에 안전하게 추가합니다.

### 절차

1. **[`ml.jaewook.dev`](https://ml.jaewook.dev/)에서 모델 다운로드**
   - Atlas oMLX 대시보드에서 사용할 MLX 모델을 다운로드합니다.
2. **실제 oMLX 모델 ID 확인**
   - `ml.jaewook.dev` 대시보드(또는 Atlas oMLX `GET /v1/models`)에 표시되는 **정확한 모델 ID**를 확인합니다.
   - 참고: HuggingFace Repo 이름이 `mlx-community/Qwen4-35B-A3B-oQ4e-mtp`여도 oMLX `/v1/models`에서는 보통 로컬 디렉터리 이름인 `Qwen4-35B-A3B-oQ4e-mtp`로 노출됩니다. 배포 단계에서 Axis가 실제 Atlas oMLX `/v1/models`와 대조하므로 일치하는 ID를 사용해야 합니다.
3. **[`services/aigateway/config.yaml`](./config.yaml)에 모델 추가**
   - 아래 **두 곳**을 모두 수정합니다:
     1. `litellm_settings.public_model_groups`에 사용자에게 보여줄 `model_name` 추가
     2. `model_list`에 동일한 `model_name`과 `litellm_params.model: "openai/<oMLX 모델 ID>"` 추가
   ```yaml
   litellm_settings:
     public_model_groups:
       # ... 기존 모델들 ...
       - "Qwen 4 35B A3B (4Bit)"

   model_list:
     - model_name: "Qwen 4 35B A3B (4Bit)"
       litellm_params:
         model: "openai/Qwen4-35B-A3B-oQ4e-mtp"
         api_base: "os.environ/ATLAS_OPEN_API_BASE"
         api_key: "omlx-local"
         temperature: 0.6
         top_p: 0.95
         input_cost_per_token: 0.00000075
         output_cost_per_token: 0.00000375
       model_info:
         mode: "chat"
         max_input_tokens: 131072
         max_output_tokens: 16384
         supports_reasoning: true
         supports_function_calling: true
         supports_vision: true
   ```
   - (선택) 로컬에서 사전 검증:
     ```bash
     python3 services/aigateway/scripts/validate-config.py services/aigateway/config.yaml
     ```
4. **커밋 및 PR 생성 (`github.com/Jaewoook/NAL`)**
   - Conventional Commits 형식(예: `feat(aigateway): add Qwen 4 35B A3B model`)으로 커밋하고 PR을 생성합니다.
   - PR이 열리면 **AI Gateway Config CI**가 YAML 문법, 중복 키, `public_model_groups` 정합성, `openai/` 접두사 및 시크릿 누출 여부를 자동 검사합니다.
5. **PR 머지 → 자동 배포 완료**
   - `main`에 머지되면 **AI Gateway Deploy** 워크플로우가 Axis의 [`daemons/aigateway-deploy`](../../daemons/aigateway-deploy/README.md) 서명 웹훅을 즉시 호출합니다.
   - Axis 데몬은 `main` 커밋에서 `config.yaml`을 직접 가져와 ① 정적 검증 ② Atlas oMLX `/v1/models` 실존 여부 확인 ③ 격리 경로 반영 및 `aigateway` 재시작 ④ `/health/liveliness`·`/health/readiness`·`/v1/models` 헬스체크를 수행합니다.
   - 모델이 oMLX에 없으면 컨테이너를 건드리지 않고 배포를 차단하며, 재시작 후 헬스체크에 실패하면 이전 설정으로 **자동 롤백**하고 GitHub Actions 및 Slack으로 결과를 알립니다.
   - **주의 (`STORE_MODEL_IN_DB=True`)**: `config.yaml`에 정의된 모델은 파일이 단일 진실 공급원(SoT)입니다. 같은 모델을 Admin UI에서 중복 등록하지 말고 항상 `services/aigateway/config.yaml` PR로만 추가·수정·삭제하세요. 또한 `services/llm/guest-config.yaml` 또는 `services/threat-herald/threat-herald.yaml`이 참조하는 모델을 제거·개명할 때는 해당 설정도 같은 PR에서 함께 업데이트해야 CI가 통과합니다.

---

## 7. Unified MCP Gateway

AI Gateway exposes LiteLLM's native Streamable HTTP MCP endpoints on `https://aigateway.jaewook.dev` with no extra hostname or custom reverse-proxy routes:

- `https://aigateway.jaewook.dev/mcp` — aggregated MCP endpoint across all servers authorized for the caller's virtual key (tools are prefixed as `<alias>-<tool_name>`, e.g. `marker-convert_pdf`).
- `https://aigateway.jaewook.dev/<alias>/mcp` — server-scoped MCP endpoint for a single registered server (e.g. `https://aigateway.jaewook.dev/marker/mcp`).

### Access control

MCP servers default to `allow_all_keys: false` with explicit `access_groups` so restricted or inference-only keys (such as `sk-openwebui-guest`) cannot invoke MCP backends. To grant a virtual key access to Marker, add `"marker"` to its MCP access groups in the AI Gateway Admin UI or via the key update API.

> **Important:** LiteLLM's `POST /key/update` replaces the `mcp_access_groups` list inside `object_permission` rather than appending to it. Inspect existing grants with `GET /key/info?key=<VIRTUAL_KEY>` first and pass the complete desired list so other MCP access groups are not revoked:

```bash
curl -fsS -X POST http://127.0.0.1:4000/key/update \
  -H "Authorization: Bearer <LITELLM_MASTER_KEY>" \
  -H "Content-Type: application/json" \
  -d '{"key": "<VIRTUAL_KEY>", "object_permission": {"mcp_access_groups": ["marker"]}}'
```

### Spend logs & rollout order

- `general_settings.spend_logs_metadata_fields.exclude` excludes `mcp_tool_call_metadata` so multi-megabyte base64 MCP tool arguments (such as Marker PDF upload chunks) are never written into PostgreSQL `LiteLLM_SpendLogs.metadata`, while the `mcp_namespaced_tool_name` column still records tool usage.
- When rolling out a new `mcp_servers` entry alongside `daemons/aigateway-deploy`, add the internal upstream token (such as `MARKER_MCP_TOKEN`) to `services/aigateway/.env` and start the backend container before (or together with) recreating `aigateway`; if the token is unset, `/v1` stays healthy while the unconfigured MCP server fails closed.

### Registering additional MCP servers

Add future internal MCP backends under `mcp_servers:` in `config.yaml` and attach their containers to `nginx_network`:

```yaml
mcp_servers:
  myserver:
    url: "http://my-mcp:8080/mcp"
    transport: "http"
    auth_type: "bearer_token"
    authentication_token: "os.environ/MY_MCP_TOKEN"
    alias: "myserver"
    description: "Short description of the MCP server"
    timeout: 60
    access_groups:
      - "myserver"
    allow_all_keys: false
```

Guidelines for new `mcp_servers` entries:
- Do not include `-` in the server key or `alias`; LiteLLM uses `-` as its default tool prefix separator.
- Reference upstream credentials via `os.environ/...` and add matching non-secret placeholders to `.env.example`.
- Keep `allow_all_keys: false` and assign an explicit `access_groups` entry.
- Keep individual Streamable HTTP JSON-RPC request payloads well below LiteLLM's default 4 MiB request body limit.
