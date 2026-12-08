FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go test ./internal/... && CGO_ENABLED=0 go build -trimpath -o /out/mj-channel ./cmd/mj-channel

FROM debian:bookworm-slim AS runtime-base
ARG KASMVNC_VERSION=1.5.2
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl openbox supervisor wmctrl xdotool x11-utils \
    python3 python3-venv fonts-noto-cjk libgtk-3-0 libdbus-glib-1-2 \
    libasound2 libx11-xcb1 libxt6 libnss3 libgbm1 \
    && curl -fL --retry 3 -o /tmp/kasmvnc.deb \
    "https://github.com/kasmtech/KasmVNC/releases/download/v${KASMVNC_VERSION}/kasmvncserver_debian_bookworm_${KASMVNC_VERSION}_amd64.deb" \
    && apt-get install -y /tmp/kasmvnc.deb \
    && rm -f /tmp/kasmvnc.deb && rm -rf /var/lib/apt/lists/*
RUN --mount=type=secret,id=github_token \
    python3 -m venv /opt/camoufox/venv \
    && /opt/camoufox/venv/bin/pip install --no-cache-dir pip==26.1.2 \
    && /opt/camoufox/venv/bin/pip install --no-cache-dir 'camoufox[geoip]==0.4.11' playwright==1.57.0 \
    && XDG_CACHE_HOME=/opt/camoufox/cache /opt/camoufox/venv/bin/python -c "import pathlib,requests; p=pathlib.Path('/run/secrets/github_token'); tok=p.read_text().strip() if p.exists() else ''; orig=requests.Session.request; requests.Session.request=lambda self,method,url,*a,**k: orig(self,method,url,*a,**{**k,'headers':{**(k.get('headers') or {}),**({'Authorization':f'Bearer {tok}'} if tok and 'api.github.com' in str(url) else {})}}); from camoufox.pkgman import CamoufoxFetcher; CamoufoxFetcher().install()" \
    && find /opt/camoufox/cache/camoufox -maxdepth 1 -type f -exec sha256sum {} \; \
    && /opt/camoufox/venv/bin/python -c "import pathlib; p=pathlib.Path('/opt/camoufox/venv/lib/python3.11/site-packages/camoufox/launchServer.js'); s=p.read_text(); assert 'server.launchServer(options)' in s; p.write_text(s.replace('server.launchServer(options)', 'options.noDefaultViewport = true; delete options.viewport; server.launchServer(options)', 1))" \
    && chown -R root:root /opt/camoufox && chmod -R a+rX,go-w /opt/camoufox
RUN useradd --uid 1000 --create-home --shell /bin/bash app \
    && mkdir -p /data/midjourney /run/midjourney /home/app/.cache/ms-playwright-go \
    && ln -s /opt/camoufox/cache/camoufox /home/app/.cache/camoufox \
    && ln -s /opt/camoufox/venv/lib/python3.11/site-packages/playwright/driver /home/app/.cache/ms-playwright-go/1.57.0 \
    && chown -R app:app /data/midjourney /run/midjourney /home/app
ENV HOME=/home/app DISPLAY=:1 PYTHONDONTWRITEBYTECODE=1 \
    GOMOUFOX_PYTHON=/opt/camoufox/venv/bin/python \
    GOMOUFOX_CAMOUFOX_PATH=/opt/camoufox/cache/camoufox \
    GOMOUFOX_SKIP_FETCH=1 XDG_CACHE_HOME=/home/app/.cache \
    PLAYWRIGHT_DRIVER_PATH=/opt/camoufox/venv/lib/python3.11/site-packages/playwright/driver
COPY --from=build /out/mj-channel /opt/midjourney/bin/mj-channel
COPY runtime/ /opt/midjourney/runtime/
RUN chmod 0755 /opt/midjourney/runtime/*.sh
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
