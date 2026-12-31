# Marker PDF conversion on Axis

Axis exposes Marker as an internal Pure MCP backend behind [AI Gateway](../aigateway/README.md) (`https://aigateway.jaewook.dev`), queues PDF conversions and stores results. The [Atlas runner](../../daemons/marker-runner) long-polls Axis over private HTTPS, downloads one PDF per slot and runs the installed Marker CLI locally. It returns Markdown and images in a ZIP. Axis validates the archive and publishes the extracted folder. Optional analysis uses LiteLLM and oMLX through the existing Atlas LLM integration.

## Convert a PDF

Install [atlas-llm-mcp](../../tools/atlas-llm-mcp) and run `atlas-llm-mcp --install-skill`. Configure `ATLAS_GATEWAY_URL=https://aigateway.jaewook.dev/v1` and your LiteLLM virtual key in `ATLAS_API_KEY` (with the `marker` MCP access group granted in AI Gateway). Use `/atlas-convert-pdf reports/scan.pdf balanced` in Claude Code or Antigravity, or `$atlas-convert-pdf reports/scan.pdf balanced` in Codex. Select a mode on the first tool call.

| Native mode | User guidance |
| --- | --- |
| `vllm` | Quality. Full-page vision OCR for difficult scans, tables and equations. Usually slowest. |
| `balanced` | Adaptive OCR. Routes complex content to the vision model. |
| `fast` | Speed. Lightweight layout and OCR with Indra on Marker 2.2.1. Older versions may need vision inference. |
| `no_ocr` | Text only. Uses embedded text and skips OCR. Scans may be empty. |
| `auto` | Device default. Marker 2.2.1 selects `fast` on Apple Silicon or CPU and `balanced` on CUDA. |
| `indra` | Speed. Native alias of `fast` on Marker 2.2.1. |
| `surya`, `accurate` | Quality. Native aliases of `vllm` on Marker 2.2.1. |

Axis defaults to `vllm` (quality). The runner reports its installed version and native mode choices on each claim and heartbeat. The client checks `get_capabilities` over MCP before uploading. An unavailable mode prompts the user to select a supported one. The runner forwards `--mode` unchanged. Restart it after upgrading Marker to refresh capabilities. For existing configurations replace `MARKER_DEFAULT_MODE=quality` with `MARKER_DEFAULT_MODE=vllm`. Persisted quality jobs migrate automatically.

## Gateway routing and authentication

Clients connect exclusively through official LiteLLM routes on `https://aigateway.jaewook.dev` using their existing AI Gateway virtual key—no extra domain, custom proxy routes or separate user token are required:

- `https://aigateway.jaewook.dev/marker/mcp` — server-scoped Marker MCP endpoint (default derived automatically by `atlas-llm-mcp` from `ATLAS_GATEWAY_URL`).
- `https://aigateway.jaewook.dev/mcp` — aggregated LiteLLM MCP gateway (tools exposed with `marker-` prefix).

LiteLLM authenticates users via virtual keys and `access_groups: ["marker"]` (`allow_all_keys: false`), then forwards calls over `nginx_network` to `http://marker-mcp:8766/mcp` (`172.22.0.16`) using the internal `MARKER_MCP_TOKEN`. For direct loopback debugging on Axis, `MARKER_MCP_TOKEN` (or a mode-0600 file at `~/.config/marker-mcp/token`) targets `http://127.0.0.1:8766/mcp`. Keep `/runner/` strictly on the private runner origin.

## Axis configuration

Run a single ASGI process per storage directory. Copy `.env.example` to `.env` inside `services/marker-mcp/` and provide distinct random `MARKER_MCP_TOKEN` and `MARKER_WORKER_TOKEN` values of at least 32 characters. `compose.yml` loads `services/marker-mcp/.env` for interpolation while resolving relative `MARKER_STORAGE_PATH` values from the NAL repository root. `MARKER_MCP_TOKEN` is shared internally between `services/aigateway` and `services/marker-mcp`; `MARKER_WORKER_TOKEN` belongs only to Axis and the Atlas runner. The following non-secret settings are optional.

```dotenv
MARKER_STORAGE_PATH="./data/pdf-convert"
MARKER_DEFAULT_MODE=vllm
MARKER_MAX_FILE_SIZE_MIB=100
MARKER_MAX_PAGES=500
MARKER_MAX_RETRIES=3
MARKER_RETENTION_HOURS=24
MARKER_CLEANUP_INTERVAL_SECONDS=300
MARKER_TIMESTAMP_FORMAT="%Y-%m-%d-%H-%M"
MARKER_TIMEZONE=Asia/Seoul
MARKER_MAX_ACTIVE_JOBS=12
MARKER_UPLOAD_TTL_HOURS=1
MARKER_QUEUE_TTL_HOURS=24
MARKER_FAILED_JOB_TTL_HOURS=24
MARKER_JOB_TIMEOUT_HOURS=6
MARKER_LEASE_SECONDS=120
MARKER_HEARTBEAT_SECONDS=30
MARKER_STORAGE_QUOTA_GIB=50
MARKER_MIN_FREE_SPACE_GIB=10
MARKER_MAX_BUNDLE_MIB=1024
```

Relative storage paths resolve from the NAL repository root. An absolute host path such as `/Volumes/Documents/pdf-convert` also works. Use a dedicated directory outside source control. Create it before startup with write access for the container user (UID 10001). The Compose include sets the NAL root as its project directory, mounts only the selected storage directory, and attaches `marker-mcp` to `nginx_network` at `172.22.0.16`.

Start with `./manage-services.sh start marker-mcp` from the NAL root. Check `http://127.0.0.1:8766/health` on Axis. Use the [private HTTPS proxy configuration](nginx-runner.conf) on a LAN-only Axis host with a certificate trusted by Atlas. The proxy must see the actual Atlas source IP. Match proxy upload limits to any larger file-size setting. Keep the runner endpoint off public routes. Apply configuration through the repository deployment workflow.

For migration or initial rollout, provision `services/marker-mcp/.env` and start `marker-mcp`, add the matching `MARKER_MCP_TOKEN` to `services/aigateway/.env` before recreating `aigateway` (and grant the `marker` MCP access group to authorized virtual keys while preserving any existing groups), install/restart the Atlas runner with its helper scripts, then update the client. Confirm `get_capabilities` returns the expected modes before sending a PDF.

## Pure MCP protocol, queue and retention

All client operations run over MCP tools on `/mcp` so binary transfers never enter LLM context and stay well below LiteLLM's 4 MiB Streamable HTTP request body limit:

| MCP tool | Purpose |
| --- | --- |
| `get_capabilities` | Return installed Marker version, supported native modes, default mode, limits and chunk size (`1.5 MiB` raw / `2 MiB` base64). |
| `begin_pdf_upload` | Pre-validate mode, size, active-job limit and storage quota, reserving a unique folder and upload slot. |
| `upload_pdf_chunk` | Append base64 PDF chunks sequentially with idempotent retry, early `%PDF-` validation and final SHA-256 verification (`finalize=true`). |
| `abort_pdf_upload` | Release an incomplete `uploading` slot and remove its staged `.part` file immediately after a client-side upload failure. |
| `convert_pdf` | Enqueue an uploaded PDF, poll conversion status and read Markdown text chunks (`offset`, `max_chars`). |
| `download_bundle_chunk` | Stream single-copy base64 JSON chunks (`structured_output=False`, avoiding duplicate payload serialization) of the cached result ZIP archive with full-archive SHA-256 verification. |

The local `atlas-llm-mcp` client handles chunked upload, polling and bundle extraction automatically, writing the result beside the input PDF or at the requested workspace destination.

```text
data/pdf-convert/
  .jobs/
  2026-12-27-14-30-scan/
    scan.md
    images/
      _page_0_Picture_1.jpeg
    metadata.json
```

Axis reserves the folder name on `begin_pdf_upload` in Seoul time. Duplicate names gain `-2`, `-3` and so on. The hidden `.jobs/` directory contains job records, in-progress `.part` uploads, pending PDFs, cached `.bundle.zip` archives and temporary transfers. Keep it private. Axis removes the PDF on success or terminal failure. Completed folders persist for 24 hours from publication even after download; cached `.bundle.zip` files are evicted after one hour of download inactivity and rebuilt on demand if downloaded again. Incomplete uploads and uploads awaiting submission expire after one hour. A job waiting in the queue for 24 hours becomes a visible failure. Failed records remain available for another 24 hours. Each attempt has a six-hour execution timeout. These intervals are independent of completed-result retention. Cleanup runs every five minutes. The service allows 12 active jobs (including active uploads) and limits each result to 1 GiB and 20,000 entries.

The 50 GiB logical storage quota includes retained documents, queue state, cached ZIP bundles, uncommitted remaining bytes of in-progress chunked uploads and quarantined files. Axis reserves temporary space for concurrent uploads, extraction and ZIP creation and keeps a 10 GiB free-space margin. A result upload needs room for the incoming archive and up to one expanded bundle. A capacity check fails cleanly before writing. Set the client bundle limit (`MARKER_MAX_BUNDLE_MIB`) and private proxy limit to match any increased server limit. Inspect invalid records and their PDFs under `.jobs/quarantine/` manually. Quarantined data counts toward the quota until removed.

A runner renews its two-minute assignment every 30 seconds. Set the lease to more than twice the heartbeat interval. Retry temporary heartbeat failures until expiry. A revoked lease ends the attempt immediately. Expired assignments and transient failures allow up to three retries after the initial attempt. Invalid PDFs, unsupported modes and malformed results fail immediately. The runner removes temporary job files after each attempt. State survives an Axis service restart.

## Offline checks

Run `python3 -m unittest discover -s services/marker-mcp/tests` with the Atlas MCP test dependencies. Run the runner tests from `daemons/marker-runner` with `go test -race ./...`.
