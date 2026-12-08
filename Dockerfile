FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go test ./internal/... && CGO_ENABLED=0 go build -trimpath -o /out/mj-channel ./cmd/mj-channel

FROM registry.cn-qingdao.aliyuncs.com/wod/verdantflare-app:midjourney-v0.1.11 AS runtime-base
USER root
COPY --from=build /out/mj-channel /opt/midjourney/bin/mj-channel
COPY runtime/ /opt/midjourney/runtime/
RUN chmod 0755 /opt/midjourney/runtime/*.sh \
    && /opt/camoufox/venv/bin/python -c "import pathlib; p=pathlib.Path('/opt/camoufox/venv/lib/python3.11/site-packages/camoufox/launchServer.js'); s=p.read_text(); assert 'server.launchServer(options)' in s; p.write_text(s.replace('server.launchServer(options)', 'options.noDefaultViewport = true; delete options.viewport; server.launchServer(options)', 1))"
USER 1000
RUN /opt/midjourney/bin/mj-channel selfcheck

FROM runtime-base AS test
USER root
RUN apt-get update && apt-get install -y --no-install-recommends xvfb && rm -rf /var/lib/apt/lists/*
COPY tests/windowcheck.py /opt/midjourney/tests/windowcheck.py
USER 1000
RUN /opt/midjourney/runtime/test-windows.sh

FROM runtime-base AS production
EXPOSE 8000 8001 48083
STOPSIGNAL SIGTERM
ENTRYPOINT ["/opt/midjourney/runtime/entrypoint.sh"]
