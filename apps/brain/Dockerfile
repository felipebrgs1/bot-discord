# Build: resolve as dependencias com o uv a partir do lockfile.
FROM python:3.13-slim-trixie AS build
COPY --from=ghcr.io/astral-sh/uv:0.13.13 /uv /bin/uv
WORKDIR /app
ENV UV_COMPILE_BYTECODE=1 UV_LINK_MODE=copy UV_PYTHON_DOWNLOADS=never
COPY pyproject.toml uv.lock ./
RUN uv sync --locked --no-dev --no-install-project
COPY src ./src
RUN uv sync --locked --no-dev --no-editable

# Runtime: so o venv pronto, sem uv e sem codigo-fonte solto.
FROM python:3.13-slim-trixie
RUN useradd --system --uid 1001 --no-create-home brain
COPY --from=build /app/.venv /app/.venv
ENV PATH="/app/.venv/bin:$PATH" PYTHONUNBUFFERED=1
USER brain
EXPOSE 8000
CMD ["python", "-m", "brain.main"]
