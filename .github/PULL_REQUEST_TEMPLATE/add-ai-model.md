## 새 AI 모델 추가 요청

### 모델 정보
- **표시 이름 (`model_name`)**: 예) `Qwen 4 35B A3B (4Bit)`
- **oMLX 모델 ID (`litellm_params.model`)**: 예) `openai/Qwen4-35B-A3B-oQ4e-mtp`
- **다운로드 출처 (`ml.jaewook.dev`)**: 예) `mlx-community/Qwen4-35B-A3B-oQ4e-mtp`

### 체크리스트
- [ ] `ml.jaewook.dev`에서 원하는 모델을 다운로드 완료했습니다.
- [ ] `ml.jaewook.dev`(oMLX `/v1/models`)에 표시되는 **정확한 모델 ID**를 확인했습니다. (보통 HuggingFace `org/` 접두사가 빠진 로컬 모델 ID를 사용하며, `config.yaml`에는 `openai/<모델ID>` 형태로 적습니다.)
- [ ] `services/aigateway/config.yaml`의 **`model_list`**에 모델 항목을 추가했습니다.
- [ ] `services/aigateway/config.yaml`의 **`litellm_settings.public_model_groups`**에도 동일한 `model_name`을 추가했습니다.
- [ ] `api_key`에 실제 비밀 키가 아닌 `omlx-local` 또는 `os.environ/...`만 사용했습니다.
- [ ] PR 커밋 메시지 및 제목이 Conventional Commits 규칙(예: `feat(aigateway): add <model-name> model`)을 따릅니다.

### 머지 후 동작
- PR이 `main`에 머지되면 `AI Gateway Deploy` 워크플로우가 Axis에 자동 배포합니다.
- 배포 전 Atlas oMLX `/v1/models`에 모델이 실제로 존재하는지 확인하며, 헬스체크 실패 시 이전 설정으로 자동 롤백되고 Slack 및 GitHub Actions에 결과가 표시됩니다.
