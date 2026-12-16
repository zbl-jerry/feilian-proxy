#!/bin/sh
set -eu

cd /opt/apps/com.volcengine.feilian/files
for path in corplink Corplink corplink-cli resources locales chrome-sandbox libvk_swiftshader.so \
    /usr/local/bin/corplink-cli /usr/local/bin/Corplink /tmp/feilian.deb; do
    if [ -e "$path" ] || [ -L "$path" ]; then
        echo "Unexpected file in headless image: $path" >&2
        exit 1
    fi
done

test -x /usr/local/bin/feilian-agent
test -x ./corplink-service
test -x ./bin/corplink-uc
test -s ./lib/.lib.sign
test -s ./resource/zh.json
test -d ./data/edlp
test -s /usr/share/doc/feilian-proxy/Corplink-headless-LICENSE
for file in ./corplink-service ./bin/corplink-uc ./lib/*.so; do
    case "$file" in
        ./lib/*) deps=$(LD_LIBRARY_PATH="$PWD/lib" ldd "$file") ;;
        *) deps=$(ldd "$file") ;;
    esac
    case "$deps" in
        *"not found"*) echo "Missing dependency for $file: $deps" >&2; exit 1 ;;
    esac
done
du -sh .
