# svst lab: Asterisk built from source.
# Lab-only image; nothing here is shipped with the Super VoIP SIP Tester app.
FROM debian:trixie-slim

ARG ASTERISK_VERSION=24-current
# 1 = build the G.729 module (asterisk-g72x + bcg729, GPL; lab use only)
ARG WITH_G729=1

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential ca-certificates wget curl git pkg-config bzip2 patch python3 \
      autoconf automake libtool gettext-base procps xmlstarlet \
      libedit-dev libjansson-dev libsqlite3-dev uuid-dev libxml2-dev libssl-dev \
      libsrtp2-dev libcurl4-openssl-dev libopus-dev libbcg729-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /usr/src/asterisk
RUN wget -qO- "https://downloads.asterisk.org/pub/telephony/asterisk/asterisk-${ASTERISK_VERSION}.tar.gz" \
      | tar xz --strip-components=1 \
    && ./configure --with-pjproject-bundled --with-srtp

RUN make menuselect.makeopts \
    && menuselect/menuselect \
         --disable BUILD_NATIVE \
         --enable codec_opus \
         --enable CORE-SOUNDS-EN-ULAW \
         --enable MOH-OPSOUND-ULAW \
         menuselect.makeopts \
    && if grep -qw codec_opus menuselect.makeopts; then echo "codec_opus could not be enabled" >&2; exit 1; fi

# Bundled pjproject is not reliable with parallel make; build it serially first.
RUN make -C third-party

RUN make -j"$(nproc)" && make install && ldconfig

# Stock sample configs (quiet "missing config" errors); the lab's own files from
# asterisk/etc are rendered over these at container start.
RUN make samples

# G.729 (bcg729-backed) codec module
RUN if [ "$WITH_G729" = "1" ]; then \
      git clone --depth 1 https://github.com/arkadijs/asterisk-g72x.git /usr/src/g72x \
      && cd /usr/src/g72x \
      && ./autogen.sh \
      && ./configure CFLAGS="-O2" --with-bcg729 --with-asterisk-includes=/usr/src/asterisk/include \
      && make && make install \
      && rm -rf /usr/src/g72x ; \
    fi

COPY entrypoint.sh /usr/local/bin/lab-entrypoint
RUN chmod +x /usr/local/bin/lab-entrypoint

ENTRYPOINT ["/usr/local/bin/lab-entrypoint"]
CMD ["asterisk", "-f", "-vvv"]
