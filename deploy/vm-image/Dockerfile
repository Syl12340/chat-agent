ARG BASE_IMAGE
ARG GO_IMAGE
FROM ${GO_IMAGE} AS go-toolchain
FROM ${BASE_IMAGE}

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
       bash ca-certificates curl git ripgrep jq python3 python3-pip python3-venv nodejs npm sqlite3 build-essential \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -m 0755 /workspace /run/ca
COPY --from=go-toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}" GOTOOLCHAIN=local
COPY --chmod=0755 ca-guestd ca-hypercall /usr/local/bin/
WORKDIR /workspace
ENTRYPOINT ["/usr/local/bin/ca-guestd"]
CMD ["idle"]
