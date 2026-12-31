FROM python:3.12-slim AS base

RUN useradd --create-home --uid 10001 marker \
    && install -d -o marker -g marker /home/marker/.cache
WORKDIR /app

FROM base AS axis
RUN pip install --no-cache-dir 'mcp>=1.30,<2' 'uvicorn>=0.34,<1' tzdata
COPY server.py jobs.py .
USER marker
CMD ["uvicorn", "server:app", "--factory", "--host", "0.0.0.0", "--port", "8766", "--no-proxy-headers", "--no-access-log"]
