# The browser worker's image (kiff/planque#86): Chromium's headless shell and
# the worker binary, nothing else. Run next to planque, reachable only by it,
# with PLANQUE_WORKER_KEY_SHA256 set to the SHA-256 of the key planque
# presents. The same image runs hosted (a container function in eu-west-1)
# and self-hosted beside planque.
#
# Debian trixie's chromium-headless-shell, not the full chromium package: the
# full browser depends on GTK, which brings gdk-pixbuf and through it libtiff,
# image and desktop libraries a page never reaches (Chromium decodes images
# itself). The headless shell needs none of them. Both bases are pinned by
# digest (multi-arch indexes; the worker is built for linux/arm64). The
# packages are not: apt installs what trixie and trixie-security carry at
# build time, and brings what the base came with up to them (Chromium runs on
# the base's libc), so a rebuild takes every security release there is, and the
# newest Chromium. The build prints that version, so a scan or a test names the
# Chromium it checked.
#
# Real fonts, so a page renders as it does for a person: Noto for the
# world's scripts (Arabic, Hebrew, Devanagari, Thai and the rest), its CJK
# set, and colour emoji, beside Liberation. Without them those pages draw
# boxes, a broken browser rather than a true one. Nothing else about the
# browser is changed.
#
# Perl goes once the packages are in: it's Debian's own, for installing them,
# and nothing in the running image starts it. So its flaws aren't this image's,
# and a page that broke out of Chromium finds no such interpreter.

FROM golang:1.26.12-trixie@sha256:a4e5273a163a48d467ecdf092c9c56e64c3c5d239912fd283b6185c7876da915 AS build
WORKDIR /src
COPY go.mod ./
COPY . .
# The commit the image is built from, reported on the worker's /contract
# (and planque's /healthz as browser_commit), so a read-back proves which
# code runs.
ARG COMMIT=unknown
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -X github.com/kiff/planque/internal/browser.WorkerCommit=${COMMIT}" -o /out/browserworker ./cmd/browserworker

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
RUN apt-get update \
 && apt-get upgrade -y \
 && apt-get install -y --no-install-recommends chromium-headless-shell fonts-liberation fonts-noto-core fonts-noto-cjk fonts-noto-color-emoji ca-certificates tini \
 && apt-get autoremove -y \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/* \
 && dpkg --purge --force-depends --force-remove-essential perl-base \
 && chromium-headless-shell --version \
 && useradd --create-home --uid 10001 worker
COPY --from=build /out/browserworker /usr/local/bin/browserworker
# /tmp is the task's own volume, over a read-only root: declared here, so the
# volume takes this directory's mode (1777) and the worker can write to it.
VOLUME ["/tmp"]
USER worker
ENV PLANQUE_CHROME=/usr/bin/chromium-headless-shell \
    PLANQUE_WORKER_INIT=/usr/bin/tini \
    PLANQUE_WORKER_LISTEN=:8787 \
    HOME=/home/worker
EXPOSE 8787
# The worker is the entrypoint, not tini: started first, it takes the agent's
# seeds out of the environment, then becomes tini (PLANQUE_WORKER_INIT), which
# starts it again as its child. A first process keeps the environment it was
# started with in /proc/1/environ, readable by Chromium's user, so tini must
# never be started with the seeds. deploy/browserworker/environ-check.sh reads
# every process's environment in the running image.
ENTRYPOINT ["/usr/local/bin/browserworker"]
