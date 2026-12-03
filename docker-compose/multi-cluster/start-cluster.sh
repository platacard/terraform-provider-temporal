#!/bin/sh
# Patches the stock auto-setup config template so that this container runs a
# cluster named $CLUSTER_NAME with global namespaces enabled and its own
# initial failover version, then hands over to the image's entrypoint.
set -eu

tmpl=/etc/temporal/config/config_template.yaml
sed \
  -e 's/enableGlobalNamespace: false/enableGlobalNamespace: true/' \
  -e "s/\"active\"/\"${CLUSTER_NAME}\"/g" \
  -e "s/^        active:\$/        ${CLUSTER_NAME}:/" \
  -e "s/initialFailoverVersion: 1\$/initialFailoverVersion: ${INITIAL_FAILOVER_VERSION}/" \
  "$tmpl" > /tmp/config_template.yaml
# The template is owned by root, but its directory is writable by the
# temporal user, so the file can be replaced.
rm -f "$tmpl"
cp /tmp/config_template.yaml "$tmpl"

exec /etc/temporal/entrypoint.sh autosetup
