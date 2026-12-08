#!/bin/sh
set +x
set -eu

export DNS_RESOLVER="${DNS_RESOLVER:-$(awk '/^nameserver/ { print $2; exit }' /etc/resolv.conf)}"
export PART3_BACKEND="${PART3_BACKEND:-part3:8000}"
export DEVELOPER_BACKEND="${DEVELOPER_BACKEND:-developer-receiver:8090}"
if [ -z "$DNS_RESOLVER" ]; then
    echo "No DNS resolver found in /etc/resolv.conf" >&2
    exit 1
fi

# Kubernetes must opt in explicitly; a missing setting cannot disable staging auth.
if [ -n "${KUBERNETES_SERVICE_HOST:-}" ] && [ "${STAGING_AUTH_REQUIRED:-}" != true ]; then
    echo 'Kubernetes requires STAGING_AUTH_REQUIRED=true' >&2
    exit 1
fi
case "${STAGING_AUTH_REQUIRED:-false}" in
true)
    if [ ! -s /etc/nginx/auth/htpasswd ] || [ ! -r /etc/nginx/auth/htpasswd ]; then
        echo 'Staging authentication password file is missing or unreadable' >&2
        exit 1
    fi
    # The deployment manifest names the host; reject anything but a plain DNS name.
    case "${STAGING_PUBLIC_HOST:-}" in
    '' | *[![:lower:][:digit:].-]* | .* | *. | *..*)
        echo 'STAGING_PUBLIC_HOST must be a lowercase DNS hostname' >&2
        exit 1
        ;;
    esac
    export STAGING_PUBLIC_HOST
    export AUTH_REALM='Company 2 staging'
    ;;
false) export AUTH_REALM=off ;;
*)
    echo 'Invalid STAGING_AUTH_REQUIRED setting' >&2
    exit 1
    ;;
esac

# Substitute only deployment settings; preserve nginx request variables.
# shellcheck disable=SC2016
envsubst '${DNS_RESOLVER} ${PART3_BACKEND} ${DEVELOPER_BACKEND} ${AUTH_REALM}' \
    </etc/nginx/templates/shared.conf.template \
    >/etc/nginx/shared-server.conf
cp /etc/nginx/templates/default.conf.template /etc/nginx/conf.d/default.conf
rm -f /etc/nginx/conf.d/public.conf
if [ "${STAGING_AUTH_REQUIRED:-false}" = true ]; then
    # shellcheck disable=SC2016
    envsubst '${STAGING_PUBLIC_HOST}' \
        </etc/nginx/templates/public.conf.template \
        >/etc/nginx/conf.d/public.conf
fi
exec nginx -g 'daemon off;'
