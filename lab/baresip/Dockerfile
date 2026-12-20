# svst lab: baresip SIP client (libre + baresip from source), used by `make calltest`.
FROM debian:trixie-slim

ARG RE_VERSION=v4.14.0
ARG BARESIP_VERSION=v4.14.0

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential cmake git pkg-config ca-certificates python3 \
      libssl-dev zlib1g-dev libopus-dev libspandsp-dev libsndfile1-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /usr/src
RUN git clone --depth 1 --branch "$RE_VERSION" https://github.com/baresip/re.git \
    && cmake -S re -B re/build -DCMAKE_BUILD_TYPE=Release \
    && cmake --build re/build -j"$(nproc)" \
    && cmake --install re/build \
    && ldconfig

RUN git clone --depth 1 --branch "$BARESIP_VERSION" https://github.com/baresip/baresip.git \
    && cmake -S baresip -B baresip/build -DCMAKE_BUILD_TYPE=Release \
    && cmake --build baresip/build -j"$(nproc)" \
    && cmake --install baresip/build \
    && ldconfig \
    && for m in auresamp g711 g722 opus ausine aufile srtp dtls_srtp ice stun ctrl_tcp account menu; do \
         test -f /usr/local/lib/baresip/modules/$m.so || { echo "missing baresip module: $m" >&2; exit 1; }; \
       done

COPY calltest.py /usr/local/bin/calltest
RUN chmod +x /usr/local/bin/calltest
ENTRYPOINT ["calltest"]
