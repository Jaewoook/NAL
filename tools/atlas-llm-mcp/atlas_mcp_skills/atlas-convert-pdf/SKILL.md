---
name: atlas-convert-pdf
description: Convert a workspace PDF to Markdown and images through Atlas LLM MCP. Use for /atlas-convert-pdf, questions about its options, or requests to convert or OCR a PDF with Atlas.
---

# Convert a PDF with Atlas

For no arguments, `--help`, or a question about usage, show the Usage section below and stop before calling any tools. If the user gives an unknown mode, show the choices and ask which to use. Treat quoted paths as single arguments. A destination can follow the PDF directly when the mode is omitted.

Before uploading, give the native mode name, explain its purpose using the table below and say where you will save the files. Mention only relevant caveats from Usage. For an omitted mode, say that Axis will choose its configured default, normally `vllm` for quality. Give this notice once, then proceed automatically. For example, “I’ll use balanced OCR and save the Markdown and images in a timestamped folder beside the PDF. Check the equations against the scan.”

Call `convert_pdf` on `atlas-llm` with `pdf_path` and the absolute workspace root as `workspace`. Include `mode` and `output_path` only when supplied. For `queued`, `running` or `interrupted`, resume with the returned `document_id`, `output_path`, original `workspace` and `mode` if present. Never upload again when resuming. If the connection stays interrupted, give the user the receipt for later recovery. When ready, report the returned Markdown path and actual mode if available.

On failure, report the error. If a mode is unavailable, explain the supported choices and ask before switching modes or resubmitting the PDF. For a requested summary or analysis after success, call `run_agent_task` on `atlas-llm` with the same workspace and the saved Markdown path.

## Usage

```text
/atlas-convert-pdf <pdf-path> [mode] [output-path]
/atlas-convert-pdf report.pdf
/atlas-convert-pdf report.pdf fast
/atlas-convert-pdf paper.pdf vllm
/atlas-convert-pdf "lab notes.pdf" balanced ./notes/
```

Use `$atlas-convert-pdf` in Codex. Run with no arguments or `--help` to see these options.

| Native mode | User guidance |
| --- | --- |
| `vllm` | Quality. Full-page vision OCR for difficult scans, tables and equations. Usually slowest. |
| `balanced` | Adaptive OCR. Routes complex content to the vision model. |
| `fast` | Speed. Lightweight layout and OCR with Indra on Marker 2.2.1. Older versions may need vision inference. |
| `no_ocr` | Text only. Uses embedded text and skips OCR. Scans may be empty. |
| `auto` | Device default. Marker 2.2.1 selects `fast` on Apple Silicon or CPU and `balanced` on CUDA. |
| `indra` | Speed. Native alias of `fast` on Marker 2.2.1. |
| `surya`, `accurate` | Quality. Native aliases of `vllm` on Marker 2.2.1. |

Omitting the mode uses the Axis default, normally `vllm` (quality). The client checks the available modes before uploading. With Marker 2.1.0, use `balanced` for vision-assisted OCR.

- Default limits are 100 MiB and 500 pages per PDF. Unlock password-protected PDFs first.
- Large jobs can take several minutes. Check scanned text, numbers and equations against the original.
- The client extracts a ZIP with Markdown, images and metadata into a timestamped folder beside the PDF. Axis keeps its copy for 24 hours by default.
- For custom output, choose a new workspace directory or a new `.md` file with an existing parent. An explicit `.md` path puts images and metadata in a sibling `.assets` folder.
