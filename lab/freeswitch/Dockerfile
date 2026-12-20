# svst lab: FreeSWITCH (upstream image) + mod_bcg729, so FreeSWITCH can transcode G.729
# (the stock mod_g729 is passthrough only). Lab-only image: bcg729 is GPLv3 and is never
# shipped with the Super VoIP SIP Tester app.
ARG FREESWITCH_IMAGE=ghcr.io/patrickbaus/freeswitch-docker:1.11.5

FROM ${FREESWITCH_IMAGE} AS build
ARG MOD_BCG729_REF=4203247dee4719545005ec7ab9ea536fc83df1d8
RUN apk add --no-cache build-base cmake git bash
WORKDIR /src
# The module's Makefile expects headers in /usr/include/freeswitch, as this image has them.
# It clones bcg729 1.1.1 and links it statically into mod_bcg729.so. bcg729 1.1.1 declares an
# old cmake_minimum_required that CMake 4 rejects, hence CMAKE_POLICY_VERSION_MINIMUM.
RUN git clone https://github.com/xadhoom/mod_bcg729.git . \
 && git checkout "$MOD_BCG729_REF" \
 && make CMAKE="cmake -DCMAKE_POLICY_VERSION_MINIMUM=3.5" \
 && test -f mod_bcg729.so

FROM ${FREESWITCH_IMAGE}
COPY --from=build /src/mod_bcg729.so /usr/lib/freeswitch/mod/mod_bcg729.so
