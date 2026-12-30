# Surya MLX on Atlas

Surya OCR 2.5 serves vision inference for Marker's `balanced` and `vllm` modes. The `ai.surya.server` LaunchAgent runs `mlx_vlm.server` on Atlas at `http://127.0.0.1:8768/v1`. Marker connects from the same macOS host.

## Install and manage

On Atlas, run these commands as the logged-in macOS user. Install `uv` first if it is missing (`brew install uv`).

```sh
./manage-daemon.sh install surya
./manage-daemon.sh start surya
./manage-daemon.sh status surya
./manage-daemon.sh restart surya
./manage-daemon.sh stop surya
./daemons/surya/service.sh logs
```

Installation provisions a Python 3.12 environment and downloads the pinned [8-bit MLX conversion of Surya OCR 2.5](https://huggingface.co/kltng/surya-ocr-2.5-mlx-8bit) from Hugging Face. The runtime and separate model cache live under `~/.local/share/nal-surya` by default. Set `SURYA_DATA_DIR` to an absolute path before installing to use a different location. The installer stores the service property list under the data directory. The [Marker runner](../marker-runner) starts Surya as needed and unloads it after the configured idle period. A reinstall moves the previous login LaunchAgent out of the automatic startup directory. `./manage-daemon.sh uninstall surya` removes the LaunchAgent and keeps the environment and model cache.

Status reports the model once it loads. Use the error log at `~/Library/Logs/surya/surya.err.log` if it fails to load. The runtime pins Transformers 5.17.0 to preserve Surya's character-level tokenizer. [Datalab MLX setup](https://github.com/datalab-to/surya#mlx-backend-apple-silicon)

## Native CLI check

The runner tracks ownership using `.marker-runner-owned` in the data directory. Startup recovery and idle shutdown only unload a service started by the runner. Manually started instances require manual shutdown. The runner sets the MLX URL and disables automatic startup inside Marker. It sets `SURYA_GUIDED_LAYOUT=false` for the installed MLX backend. To test a scanned PDF manually, start Surya and wait for status to show the loaded model. Stop the service afterward.

```sh
SURYA_INFERENCE_BACKEND=mlx \
SURYA_INFERENCE_URL=http://127.0.0.1:8768/v1 \
SURYA_INFERENCE_AUTOSTART=false \
SURYA_GUIDED_LAYOUT=false \
marker_single scan.pdf --mode balanced
```
