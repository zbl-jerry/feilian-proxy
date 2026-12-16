FROM ubuntu:24.04 AS package
COPY feilian.deb /tmp/feilian.deb
RUN set -eu; deb=/tmp/feilian.deb; \
    test "$(dpkg-deb -f "$deb" Package)" = com.volcengine.feilian; \
    test "$(dpkg-deb -f "$deb" Architecture)" = arm64; \
    test "$(dpkg-deb -f "$deb" Version)" = 3.3.24; \
    dpkg-deb -x "$deb" /extracted

# Keep the service and its dynamically loaded helpers, without the Electron desktop.
WORKDIR /extracted/opt/apps/com.volcengine.feilian/files
RUN set -eu; \
    dest=/runtime/opt/apps/com.volcengine.feilian/files; \
    mkdir -p "$dest" /runtime/etc/NetworkManager/dnsmasq.d; \
    cp -a corplink-service bin lib conf data resource icudtl.dat dnsmasq.sh \
        LICENSE.electron.txt LICENSES.chromium.html "$dest/"; \
    cp -a ../info "$dest/../"; \
    cp -a /extracted/etc/NetworkManager/dnsmasq.d/corplink.conf /runtime/etc/NetworkManager/dnsmasq.d/

FROM ubuntu:24.04
LABEL org.opencontainers.image.source="https://github.com/zbl-jerry/feilian-proxy"
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates iproute2 iptables iputils-ping curl dnsmasq-base libnss3-tools libglib2.0-0t64 tini \
    && rm -rf /var/lib/apt/lists/*
COPY --from=package /runtime/ /
WORKDIR /opt/apps/com.volcengine.feilian/files
RUN mkdir -p /var/lib/feilian-proxy /run
COPY --chmod=755 feilian-agent /usr/local/bin/feilian-agent
COPY Corplink-headless-LICENSE /usr/share/doc/feilian-proxy/Corplink-headless-LICENSE
ENTRYPOINT ["/usr/bin/tini","--","/usr/local/bin/feilian-agent"]
