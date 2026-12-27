---
name: atlas-convert-pdf
description: Convert a workspace PDF to Markdown and images through Atlas LLM MCP. Use for /atlas-convert-pdf, questions about its options, or requests to convert or OCR a PDF with Atlas.
---

# Convert a PDF with Atlas

For no arguments, `--help`, or a question about usage, show the Usage section below and stop before calling any tools. If the user gives an unknown mode, show the choices and ask which to use. Treat quoted paths as single arguments. A destination can follow the PDF directly when the mode is omitted.

Before uploading, tell the user which mode and destination you will use. Mention only relevant caveats from Usage. For an omitted mode, say that Axis will choose its configured default. Give this notice once, then proceed automatically. For example, “I’ll use balanced OCR and save the Markdown and images in a timestamped folder beside the PDF. Check the equations against the scan.”

Call `convert_pdf` on `atlas-llm` with `pdf_path` and the absolute workspace root as `workspace`. Include `mode` and `output_path` only when supplied. For `queued` or `running`, poll with just the returned `document_id`, `output_path` and original `workspace`. When ready, report the returned Markdown path and actual mode if available.

On failure, report the error. If a mode is unavailable, explain the supported choices and ask before switching modes or resubmitting the PDF. For a requested summary or analysis after success, call `run_agent_task` on `atlas-llm` with the same workspace and the saved Markdown path.

## Usage

```text
/atlas-convert-pdf <pdf-path> [mode] [output-path]
/atlas-convert-pdf report.pdf
/atlas-convert-pdf report.pdf fast
/atlas-convert-pdf paper.pdf quality
/atlas-convert-pdf "lab notes.pdf" balanced ./notes/
```

Use `$atlas-convert-pdf` in Codex. Run with no arguments or `--help` to see these options.

| Mode | When to use it |
| --- | --- |
| `quality` | Full-page vision OCR for equations, complex layouts and difficult scans. Usually slowest. |
| `balanced` | Mixed digital and scanned pages. Marker selects OCR by content. |
| `auto` | Uses the same page-by-page routing as `balanced`. |
| `fast` | Simple digital PDFs when speed matters most. |

Omitting the mode uses the Axis default, normally `quality`. Full-page OCR requires a compatible Marker CLI. With Marker 2.1.0, use `balanced` for vision-assisted OCR.

- Default limits are 100 MiB and 500 pages per PDF. Unlock password-protected PDFs first.
- Large jobs can take several minutes. Check scanned text, numbers and equations against the original.
- The client extracts a ZIP with Markdown, images and metadata into a timestamped folder beside the PDF. Axis keeps its copy for 24 hours by default.
- For custom output, choose a new workspace directory or a new `.md` file with an existing parent. An explicit `.md` path puts images and metadata in a sibling `.assets` folder.
