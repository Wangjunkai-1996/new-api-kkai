#!/bin/sh
# Build the Python worker in a throwaway Debian stage, with no network access.
set -eu

cd /media/inputs
sha256sum --strict -c ../SHA256SUMS
test "$(find . -type f | wc -l)" -eq "$(wc -l < ../SHA256SUMS)"
test -z "$(find . -type l -print -quit)"
root=/package
python="$root/usr/local/lib/python3.12"
install -D /usr/local/bin/python3.12 "$root/usr/local/bin/python3.12"
install -D /usr/local/lib/libpython3.12.so.1.0 "$root/usr/local/lib/libpython3.12.so.1.0"
cp -R /usr/local/lib/python3.12 "$python"
rm -r "$python/site-packages" "$python/ensurepip"
python3.12 -IBm pip --isolated --disable-pip-version-check install \
    --no-cache-dir --no-compile --no-index --only-binary=:all: --ignore-installed \
    --target "$python/site-packages" -r /requirements.txt wheels/*.whl
rm -r "$python/site-packages/bin"
install -d "$python/site-packages/skydive"
install -m 0644 skydive/*.py "$python/site-packages/skydive/"

# distroless/static has no dynamic loader. Keep CPython's runtime libraries
# and the Debian licenses, leaving the shell, package managers and tools out.
find "$python" -type f -name '*.so*' -print0 | xargs -0 ldd /usr/local/bin/python3.12 > /tmp/linked
awk '$3 ~ "^/(usr/)?lib/x86_64-linux-gnu/" {print $3}' /tmp/linked | sort -u > /tmp/libs
cp -L --parents /lib64/ld-linux-x86-64.so.2 "$root"
xargs -a /tmp/libs cp -L --parents -t "$root"
install -D -m 0644 ../SHA256SUMS "$root/licenses/skydive/SHA256SUMS"
cp -L --parents /usr/share/doc/*/copyright /usr/share/common-licenses/* "$root/licenses/skydive/"
