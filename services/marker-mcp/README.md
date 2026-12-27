# Marker PDF conversion on Axis

Axis authenticates clients, queues PDF conversions and stores results. The [Atlas runner](../../daemons/marker-runner) long-polls Axis over private HTTPS, downloads one PDF per slot and runs the installed Marker CLI locally. It returns Markdown and images in a ZIP. Axis validates the archive and publishes the extracted folder. Optional analysis uses LiteLLM and oMLX through the existing Atlas LLM integration.

## Convert a PDF

Install [atlas-llm-mcp](../../tools/atlas-llm-mcp) and run `atlas-llm-mcp --install-skill`. Use `/atlas-convert-pdf reports/scan.pdf balanced` in Claude Code or Antigravity, or `$atlas-convert-pdf reports/scan.pdf balanced` in Codex. Select a mode on the first tool call.

| Mode | Execution |
| --- | --- |
| `quality` (default) | Full-page VLM OCR through Marker’s `vllm` mode and the native Surya MLX endpoint. Requires this mode in the installed CLI. |
| `balanced` | Marker selects the OCR pipeline using page content. |
| `auto` | Uses the same content-aware routing as `balanced`. |
| `fast` | Runs Marker’s fast path without starting the MLX service. |

Atlas’s last verified Marker 2.1.0 CLI supports `balanced` and `fast`. A quality request on that CLI returns an explicit unsupported-mode error. Use `balanced` for vision-assisted OCR with that installation.

On Axis the local client default is `http://127.0.0.1:8766/mcp`. Configure `MARKER_MCP_URL` for remote clients and supply the client token through `MARKER_MCP_TOKEN` or a mode-0600 file at `~/.config/marker-mcp/token`. The planned shared gateway will expose `https://mcp.jaewook.dev/mcp` and the companion `/documents` routes through Cloudflare Tunnel. Keep `/runner/` private. The [single-backend proxy example](nginx-marker.conf) is for isolated testing.

## Axis configuration

Run a single ASGI process per storage directory. Provide distinct random `MARKER_MCP_TOKEN` and `MARKER_WORKER_TOKEN` values of at least 32 characters through Compose. The worker token belongs to Axis and the Atlas runner. The following non-secret settings are optional.

```dotenv
MARKER_STORAGE_PATH="./data/pdf-convert"
MARKER_DEFAULT_MODE=quality
MARKER_MAX_FILE_SIZE_MIB=100
MARKER_MAX_PAGES=500
MARKER_MAX_RETRIES=3
MARKER_RETENTION_HOURS=24
MARKER_CLEANUP_INTERVAL_SECONDS=300
MARKER_TIMESTAMP_FORMAT="%Y-%m-%d-%H-%M"
MARKER_TIMEZONE=Asia/Seoul
```

Relative storage paths resolve from the NAL repository root. An absolute host path such as `/Volumes/Documents/pdf-convert` also works. Use a dedicated directory outside source control. Create it before startup with write access for the container user (UID 10001). The Compose include sets the NAL root as its project directory and mounts only the selected storage directory.

Start with `./manage-services.sh start marker-mcp` from the NAL root. Check `http://127.0.0.1:8766/health` on Axis. Use the [private HTTPS proxy configuration](nginx-runner.conf) on a LAN-only Axis host with a certificate trusted by Atlas. The proxy must see the actual Atlas source IP. Match proxy upload limits to any larger file-size setting. Keep the runner endpoint off public routes. Apply configuration through the repository deployment workflow.

## Queue and retention

The client streams a PDF to `POST /documents` with a percent-encoded `X-PDF-Name`. The first `convert_pdf` call enqueues the returned ID. Poll with that ID and use `next_offset` for text chunks. The full ZIP is available on demand at `GET /documents/{document_id}/bundle`. The client extracts it beside the input PDF or at the requested workspace destination.

```text
data/pdf-convert/
  .jobs/
  2026-12-27-14-30-scan/
    scan.md
    images/
      _page_0_Picture_1.jpeg
    metadata.json
```

Axis reserves the folder name on upload in Seoul time. Duplicate names gain `-2`, `-3` and so on. The hidden queue directory contains job records, pending PDFs and temporary transfers. Keep it private. Axis removes the PDF on success or terminal failure. Completed folders persist for 24 hours from publication even after download. Unclaimed uploads, queued jobs and failure records expire after an hour of inactivity. Cleanup runs every five minutes. The service allows 12 active jobs and limits each result to 1 GiB and 20,000 entries.

A runner renews its two-minute assignment every 30 seconds. Expired assignments and transient failures allow up to three retries after the initial attempt. Invalid PDFs, unsupported modes and malformed results fail immediately. The runner removes temporary job files after each attempt. State survives an Axis service restart.

## Offline checks

Run `python3 -m unittest discover -s services/marker-mcp/tests` with the Atlas MCP test dependencies. Run the runner tests from `daemons/marker-runner` with `go test -race ./...`.
