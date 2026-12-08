# Pinned by digest so that a rebuild contains the Alpine packages whose
# license notices are reviewed in delivery/license-notices/apk/.
# The slim variant is nginx without the five dynamic modules (acme, geoip,
# image-filter, njs and xslt) and their libraries, which the frontend never
# loads. To update, take the new index digest from
# `docker buildx imagetools inspect nginx:1.30-alpine-slim` and rerun the delivery audit.
FROM nginx:1.30-alpine-slim@sha256:e9eaa7298465eab06d618c51556fdcf3fb5061f9ff40bd28ee898fbd7ee7f900
# One worker per node core (32 on staging) only competes for the
# container's CPU limit. The build fails if the base image's
# setting is no longer found.
RUN sed -i 's/^worker_processes .*/worker_processes 4;/' /etc/nginx/nginx.conf \
    && grep -qx 'worker_processes 4;' /etc/nginx/nginx.conf
COPY index.html /usr/share/nginx/html/index.html
COPY css /tmp/assets/css
COPY js /tmp/assets/js
COPY img /usr/share/nginx/html/img
# The CSS and modules are served from /assets/<hash of their content>/,
# so browsers keep them for a year (nginx-shared.conf) and a change
# gives every file a new URL. All imports are relative, so they stay
# inside one version. index.html is checked on every load and names the
# current version. The build fails if a reference is not rewritten.
RUN set -e; cd /tmp/assets \
    && v=$(find css js -type f | sort | xargs cat | md5sum | cut -c1-12) \
    && mkdir -p "/usr/share/nginx/html/assets/$v" \
    && mv css js "/usr/share/nginx/html/assets/$v/" \
    && n=$(grep -cE '(href|src)="(css|js)/' /usr/share/nginx/html/index.html) \
    && sed -i \
        -e "s#href=\"css/#href=\"/assets/$v/css/#" \
        -e "s#src=\"js/theme-init.js\"#src=\"/assets/$v/js/theme-init.js\"#" \
        -e "s#src=\"js/main.js\"#src=\"/assets/$v/js/main.js\"#" \
        /usr/share/nginx/html/index.html \
    && test "$(grep -c "\"/assets/$v/" /usr/share/nginx/html/index.html)" -eq "$n" \
    && ! grep -qE '(href|src)="(css|js)/' /usr/share/nginx/html/index.html
COPY nginx.conf /etc/nginx/templates/default.conf.template
COPY nginx-shared.conf /etc/nginx/templates/shared.conf.template
COPY nginx-public.conf /etc/nginx/templates/public.conf.template
COPY nginx-entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
ENTRYPOINT ["/entrypoint.sh"]
