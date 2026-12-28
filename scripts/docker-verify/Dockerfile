FROM golang:1.24-bookworm AS go
FROM node:20-bookworm-slim AS node

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    git \
    tar \
    gzip \
    xz-utils \
    libstdc++6 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:/usr/local/bin:${PATH}"
ENV GOTOOLCHAIN=local

COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -sf /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -sf /usr/local/lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

WORKDIR /src
COPY . /src

RUN go build -o /usr/local/bin/tabagent-liveverify ./tools/liveverify \
    && go build -o /usr/local/bin/tabagent-core ./cmd/tabagent-core

WORKDIR /tmp

CMD ["bash"]
