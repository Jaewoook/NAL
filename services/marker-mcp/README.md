# Marker PDF conversion on Axis

Axis authenticates clients, queues PDF conversions and stores results. The [Atlas runner](../../daemons/marker-runner) long-polls Axis over private HTTPS, downloads one PDF per slot and runs the installed Marker CLI locally. It returns Markdown and images in a ZIP. Axis validates the archive and publishes the extracted folder. Optional analysis uses LiteLLM and oMLX through the existing Atlas LLM integration.

## Convert a PDF

Install [atlas-llm-mcp](../../tools/atlas-llm-mcp) and run `atlas-llm-mcp --install-skill`. Use `/atlas-convert-pdf reports/scan.pdf balanced` in Claude Code or Antigravity, or `$atlas-convert-pdf reports/scan.pdf balanced` in Codex. Select a mode on the first tool call.

| Native mode | User guidance |
| --- | --- |
| `vllm` | Quality. Full-page vision OCR for difficult scans, tables and equations. Usually slowest. |
| `balanced` | Adaptive OCR. Routes complex content to the vision model. |
| `fast` | Speed. Lightweight layout and OCR with Indra on Marker 2.2.1. Older versions may need vision inference. |
| `no_ocr` | Text only. Uses embedded text and skips OCR. Scans may be empty. |
| `auto` | Device default. Marker 2.2.1 selects `fast` on Apple Silicon or CPU and `balanced` on CUDA. |
| `indra` | Speed. Native alias of `fast` on Marker 2.2.1. |
| `surya`, `accurate` | Quality. Native aliases of `vllm` on Marker 2.2.1. |

Axis defaults to `vllm` (quality). The runner reports its installed version and native mode choices on each claim and heartbeat. The client checks authenticated `GET /documents/capabilities` before uploading. An unavailable mode prompts the user to select a supported one. The runner forwards `--mode` unchanged. Restart it after upgrading Marker to refresh capabilities. For existing configurations replace `MARKER_DEFAULT_MODE=quality` with `MARKER_DEFAULT_MODE=vllm`. Persisted quality jobs migrate automatically.

On Axis the local client default is `http://127.0.0.1:8766/mcp`. Configure `MARKER_MCP_URL` for remote clients and supply the client token through `MARKER_MCP_TOKEN` or a mode-0600 file at `~/.config/marker-mcp/token`. The planned shared gateway will expose `https://mcp.jaewook.dev/mcp` and the companion `/documents` routes through Cloudflare Tunnel. Keep `/runner/` private. The [single-backend proxy example](nginx-marker.conf) is for isolated testing.

## Axis configuration

Run a single ASGI process per storage directory. Provide distinct random `MARKER_MCP_TOKEN` and `MARKER_WORKER_TOKEN` values of at least 32 characters through Compose. The worker token belongs to Axis and the Atlas runner. The following non-secret settings are optional.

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

Relative storage paths resolve from the NAL repository root. An absolute host path such as `/Volumes/Documents/pdf-convert` also works. Use a dedicated directory outside source control. Create it before startup with write access for the container user (UID 10001). The Compose include sets the NAL root as its project directory and mounts only the selected storage directory.

Start with `./manage-services.sh start marker-mcp` from the NAL root. Check `http://127.0.0.1:8766/health` on Axis. Use the [private HTTPS proxy configuration](nginx-runner.conf) on a LAN-only Axis host with a certificate trusted by Atlas. The proxy must see the actual Atlas source IP. Match proxy upload limits to any larger file-size setting. Keep the runner endpoint off public routes. Apply configuration through the repository deployment workflow.

For migration, drain the queue and stop the old runner first. Update Axis, reinstall the runner with its new helper scripts, then update the client. The new runner requires lease settings in the claim response. Confirm the authenticated capabilities endpoint shows the expected modes before sending a PDF.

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

Axis reserves the folder name on upload in Seoul time. Duplicate names gain `-2`, `-3` and so on. The hidden queue directory contains job records, pending PDFs and temporary transfers. Keep it private. Axis removes the PDF on success or terminal failure. Completed folders persist for 24 hours from publication even after download. Uploads awaiting submission expire after one hour. A job waiting in the queue for 24 hours becomes a visible failure. Failed records remain available for another 24 hours. Each attempt has a six-hour execution timeout. These intervals are independent of completed-result retention. Cleanup runs every five minutes. The service allows 12 active jobs and limits each result to 1 GiB and 20,000 entries.

The 50 GiB logical storage quota includes retained documents, queue state and quarantined files. Axis reserves temporary space for concurrent uploads, extraction and ZIP downloads and keeps a 10 GiB free-space margin. A result upload needs room for the incoming archive and up to one expanded bundle. A capacity check can return HTTP 507 before writing. Set the client bundle limit and private proxy limit to match any increased server limit. Inspect invalid records and their PDFs under `.jobs/quarantine/` manually. Quarantined data counts toward the quota until removed.

A runner renews its two-minute assignment every 30 seconds. Set the lease to more than twice the heartbeat interval. Retry temporary heartbeat failures until expiry. A revoked lease ends the attempt immediately. Expired assignments and transient failures allow up to three retries after the initial attempt. Invalid PDFs, unsupported modes and malformed results fail immediately. The runner removes temporary job files after each attempt. State survives an Axis service restart.

## Offline checks

Run `python3 -m unittest discover -s services/marker-mcp/tests` with the Atlas MCP test dependencies. Run the runner tests from `daemons/marker-runner` with `go test -race ./...`.
