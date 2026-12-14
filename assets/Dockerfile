FROM ubuntu:24.04

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
    xvfb x11vnc jwm x11-utils xterm novnc websockify \
    ca-certificates curl tar file procps bash coreutils \
    python3-minimal strace \
    libglib2.0-0 libgtk-3-0t64 libnss3 libasound2t64 libxkbfile1 libxkbcommon-x11-0 libx11-6 \
    libxcomposite1 libxdamage1 libxrandr2 libgbm1 libpango-1.0-0 libcairo2 \
    fonts-liberation fonts-dejavu-core libfuse2t64 libwayland-server0 libegl1 \
    libxcb-icccm4 libxcb-image0 libxcb-keysyms1 libxcb-render-util0 libxcb-util1 libxcb-cursor0 \
    libxcb-xinerama0 libxcb-shape0 libxkbcommon-x11-0 \
    libwebkit2gtk-4.1-0 \
    libvulkan1 mesa-vulkan-drivers \
    && rm -rf /var/lib/apt/lists/*
ENV LANG=C.UTF-8 LC_ALL=C.UTF-8
RUN for f in /usr/lib/*/libxkbcommon-x11.so.0; do ln -sf "$(basename "$f")" "${f%.0}"; done

# Optional inner sandbox: nono (pinned release, verified checksum). Default off to keep default builds independent of nono releases.
ARG INSTALL_NONO=0
ARG NONO_VERSION=0.82.0
RUN set -eux; \
    if [ "$INSTALL_NONO" = "1" ]; then \
      dpkg_arch="$(dpkg --print-architecture)"; \
      case "$dpkg_arch" in amd64) nono_arch="x86_64-unknown-linux-gnu" ;; arm64) nono_arch="aarch64-unknown-linux-gnu" ;; *) echo "unsupported arch $dpkg_arch" >&2; exit 1 ;; esac; \
      base="https://github.com/nolabs-ai/nono/releases/download/v${NONO_VERSION}"; \
      asset="nono-v${NONO_VERSION}-${nono_arch}.tar.gz"; \
      curl -fsSL "$base/$asset" -o "/tmp/$asset"; \
      curl -fsSL "$base/SHA256SUMS.txt" -o /tmp/nono-SHA256SUMS.txt; \
      (cd /tmp && grep " $asset$" nono-SHA256SUMS.txt | sha256sum -c -); \
      tar -xzf "/tmp/$asset" -C /tmp; \
      install -m 0755 /tmp/nono /usr/local/bin/nono; \
      nono --version; \
      rm -f "/tmp/$asset" /tmp/nono-SHA256SUMS.txt /tmp/nono; \
    else \
      echo "Skipping nono install (INSTALL_NONO=$INSTALL_NONO)"; \
    fi

RUN useradd -m -s /bin/bash sandbox && mkdir -p /sandbox/app /sandbox/host-app /sandbox-share && chown -R sandbox:sandbox /sandbox
COPY entrypoint.sh /usr/local/bin/sandbox-entrypoint.sh
COPY monitor-helper.py /usr/local/bin/sandbox-monitor.py
COPY system.jwmrc /etc/jwm/system.jwmrc
RUN chmod +x /usr/local/bin/sandbox-entrypoint.sh /usr/local/bin/sandbox-monitor.py
ENV DISPLAY=127.0.0.1:99
EXPOSE 6080
USER sandbox
ENTRYPOINT ["/usr/local/bin/sandbox-entrypoint.sh"]
