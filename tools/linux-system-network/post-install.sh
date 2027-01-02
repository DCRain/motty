#!/bin/sh

# Debian runs postinst with "configure"; RPM runs %post with an install count.
case "${1:-}" in
    configure|[0-9]*) ;;
    *) exit 0 ;;
esac

# Containers and alternative init systems keep their own service policy.
if [ ! -d /run/systemd/system ] || ! command -v systemctl >/dev/null 2>&1; then
    exit 0
fi

service=tailscaled.service
# Reuse a running service and respect an explicit administrator mask.
if systemctl is-active --quiet "$service"; then
    exit 0
fi
case "$(systemctl is-enabled "$service" 2>/dev/null)" in
    masked|masked-runtime) exit 0 ;;
esac
if ! systemctl enable "$service"; then
    printf '%s\n' 'Motty: could not enable tailscaled; check the Headscale setup guide.' >&2
    exit 0
fi
if command -v deb-systemd-invoke >/dev/null 2>&1; then
    deb-systemd-invoke start "$service"
else
    systemctl start "$service"
fi
if [ "$?" -ne 0 ]; then
    printf '%s\n' 'Motty: could not start tailscaled; check the Headscale setup guide.' >&2
fi
exit 0
