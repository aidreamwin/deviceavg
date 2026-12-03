#!/usr/bin/env bash
# Parse the complete installer before running it when it is read from a pipe.
{
set -euo pipefail

die() { printf '%s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Usage:
  install.sh hub [--listen ADDRESS] [--tls-cert FILE --tls-key FILE] [--secure-cookie]
  install.sh runner [--hub-url URL] [--name NAME] [--pool NAME] [--device-model NAME] [--ca-file FILE] [--enrollment-token TOKEN | --enrollment-token-file FILE]
  Use --repo OWNER/REPO --public-key FILE to specify a release repository and key.
EOF
}

role=${1:-}
if [[ "$role" == --help || "$role" == -h ]]; then usage; exit 0; fi
if [[ "$role" != hub && "$role" != runner ]]; then usage >&2; exit 2; fi
shift
release_repo='@DEVICEAVG_REPOSITORY@'
release_tag='@DEVICEAVG_TAG@'
release_version='@DEVICEAVG_VERSION@'
release_key='@DEVICEAVG_PUBLIC_KEY@'
repo=$release_repo
public_key= tls_cert= tls_key= hub_url= pool= device_model= ca_file= ticket_file= token=
name=$(hostname)
listen=
secure_cookie=false
while (($#)); do
  case "$1" in
    --secure-cookie) secure_cookie=true; shift; continue ;;
    --help|-h) usage; exit 0 ;;
  esac
  (($# >= 2)) || die "Missing value for $1"
  case "$1" in
    --repo) repo=$2 ;;
    --public-key) public_key=$2 ;;
    --listen) listen=$2 ;;
    --tls-cert) tls_cert=$2 ;;
    --tls-key) tls_key=$2 ;;
    --hub-url) hub_url=$2 ;;
    --name) name=$2 ;;
    --pool) pool=$2 ;;
    --device-model) device_model=$2 ;;
    --ca-file) ca_file=$2 ;;
    --enrollment-token)
      [[ "$2" =~ ^[0-9a-f]{64}$ ]] || die "Invalid Runner enrollment token."
      token=$2
      ;;
    --enrollment-token-file) ticket_file=$2 ;;
    *) die "Unknown option $1" ;;
  esac
  shift 2
done
[[ -z "$ticket_file" || -z "$token" ]] || die "Use only one enrollment token option."

[[ $(uname -s) == Linux && -d /run/systemd/system ]] || die "This installer requires Linux with systemd."
((EUID == 0)) || die "Run the installer with sudo."
for tool in curl sha256sum systemctl install getent useradd; do
  command -v "$tool" >/dev/null || die "Missing dependency: $tool"
done
[[ "$repo" =~ ^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$ && "$repo" != ./* && "$repo" != ../* && "$repo" != */. && "$repo" != */.. ]] ||
  die "Provide a GitHub repository as OWNER/REPO."
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) die "This architecture has no release package." ;;
esac
service=deviceavg-$role
updater_service=deviceavg-updater@$role
config_dir=/etc/deviceavg/$role
admin_token_pending=$config_dir/.admin-token-pending
bin_dir=/opt/deviceavg/$role
data_dir=/var/lib/$service
update_dir=/var/lib/deviceavg-updater-$role
socket=/run/deviceavg-updater-$role/control.sock

umask 077
stage=$(mktemp -d)
trap 'rm -f -- "$stage"/manifest.txt "$stage"/manifest.sig "$stage"/deviceavg-* "$stage"/ticket "$stage"/release-public.pem; rmdir -- "$stage"' EXIT
if [[ -z "$public_key" ]]; then
  [[ "${repo,,}" == "${release_repo,,}" ]] || die "Provide an Ed25519 public key with --public-key for a custom repository."
  if [[ -n "$release_key" ]]; then
    command -v openssl >/dev/null || die "Missing dependency: openssl"
    public_key=$stage/release-public.pem
    printf '%s' "$release_key" | openssl base64 -d -A >"$public_key"
  fi
fi
if [[ -n "$public_key" ]]; then
  [[ -s "$public_key" ]] || die "Provide a trusted Ed25519 PEM with --public-key."
  command -v openssl >/dev/null || die "Missing dependency: openssl"
fi
installer_config=$config_dir/updater.json
if [[ -f "$installer_config" ]]; then
  pinned_repo=$(awk -F'"' '$2 == "repo" {print $4}' "$installer_config")
  [[ "${repo,,}" == "${pinned_repo,,}" ]] || die "The installed updater is pinned to $pinned_repo."
  pinned_key=$(awk -F'"' '$2 == "public_key" {print $4}' "$installer_config")
  if [[ -n "$public_key" || -n "$pinned_key" ]]; then
    cmp -s "$public_key" "$pinned_key" || die "The installed updater uses a different release key."
  fi
fi

origin=https://github.com/$repo/releases
fetch() { curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --max-redirs 5 --retry 2 --connect-timeout 10 --max-time 150 --output "$2" "$1"; }

tag_pattern='^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'
main_version_pattern='^main-[1-9][0-9]{0,8}\.[1-9][0-9]{0,5}-[0-9a-f]{12}$'
expected_tag= expected_version= suffix=
if [[ "${repo,,}" == "${release_repo,,}" ]]; then
  expected_tag=$release_tag expected_version=$release_version
  if [[ "$release_tag" == latest && "$release_version" =~ $main_version_pattern ]]; then
    suffix=-$release_version
  else
    [[ "$release_tag" =~ $tag_pattern && "$release_tag" == "$release_version" ]] || die "Invalid installer version."
  fi
  fetch "$origin/download/$release_tag/manifest$suffix.txt" "$stage/manifest.txt"
else
  fetch "$origin/latest/download/manifest.txt" "$stage/manifest.txt"
fi
read -r field manifest_repo <"$stage/manifest.txt"
[[ "$field" == repository && "${manifest_repo,,}" == "${repo,,}" ]] || die "The release belongs to a different repository."
read -r field tag < <(sed -n '2p' "$stage/manifest.txt")
[[ "$field" == tag && ( "$tag" =~ $tag_pattern || ( "$tag" == latest && "$expected_tag" == latest ) ) ]] ||
  die "The release manifest has an invalid tag."
[[ -z "$expected_tag" || "$tag" == "$expected_tag" ]] || die "Release manifest version does not match the installer."
version=$tag
if [[ "$tag" == latest ]]; then
  read -r field version < <(sed -n '3p' "$stage/manifest.txt")
  [[ "$field" == version ]] || die "The release manifest is missing a build version."
fi
[[ -z "$expected_version" || "$version" == "$expected_version" ]] || die "Release manifest version does not match the installer."
if [[ -f "$installer_config" ]]; then
  pinned_version=$(awk -F'"' '$2 == "initial_version" {print $4}' "$installer_config")
  if [[ "$version" =~ $main_version_pattern ]]; then
    [[ "$pinned_version" =~ $main_version_pattern ]] || die "The installed updater is pinned to the stable channel."
  else
    [[ "$pinned_version" =~ $tag_pattern ]] || die "The installed updater is pinned to the main channel."
  fi
fi
if [[ -n "$public_key" ]]; then
  fetch "$origin/download/$tag/manifest$suffix.sig" "$stage/manifest.sig"
  openssl pkeyutl -verify -pubin -inkey "$public_key" -rawin \
    -in "$stage/manifest.txt" -sigfile "$stage/manifest.sig" >/dev/null ||
    die "Release signature verification failed."
fi

prepare_binary() {
  local component=$1 asset digest
  asset=deviceavg-$component-linux-$arch$suffix
  digest=$(awk -v asset="$asset" '$2 == asset {print $1}' "$stage/manifest.txt")
  [[ "$digest" =~ ^[0-9a-f]{64}$ ]] || die "Missing checksum for $asset."
  fetch "$origin/download/$tag/$asset" "$stage/deviceavg-$component"
  (cd "$stage"; printf '%s  %s\n' "$digest" "deviceavg-$component" | sha256sum --check --status) ||
    die "Checksum verification failed for $asset."
  chmod 0755 "$stage/deviceavg-$component"
  [[ $("$stage/deviceavg-$component" --version) == "$version" ]] || die "Unexpected version for $asset."
}

prepare_binary "$role"
prepare_binary updater
if [[ ! -f "$config_dir/config.json" ]]; then
  if [[ "$role" == hub ]]; then
    if [[ -z "$listen" && -z "$tls_cert" && -z "$tls_key" && "$secure_cookie" == false ]] && ( : </dev/tty ) 2>/dev/null; then
      IFS= read -rp '启用 HTTPS？[y/N] ' use_https </dev/tty || use_https=
      case "${use_https,,}" in
        y|yes)
          IFS= read -rp '监听地址 [0.0.0.0:8443]：' listen </dev/tty || listen=
          listen=${listen:-0.0.0.0:8443}
          IFS= read -rp 'HTTPS 证书 PEM 文件：' tls_cert </dev/tty || die "Missing TLS certificate."
          IFS= read -rp 'HTTPS 私钥 PEM 文件：' tls_key </dev/tty || die "Missing TLS private key."
          [[ -n "$tls_cert" && -n "$tls_key" ]] || die "Provide both HTTPS files."
          ;;
      esac
    fi
    listen=${listen:-0.0.0.0:8080}
    if [[ -n "$tls_cert" || -n "$tls_key" ]]; then
      [[ -f "$tls_cert" && -f "$tls_key" ]] || die "--tls-cert and --tls-key must both be readable files."
    fi
  else
    if [[ -z "$hub_url" ]] && ( : </dev/tty ) 2>/dev/null; then
      IFS= read -rp 'Hub 地址 [http://127.0.0.1:8080]：' hub_url </dev/tty || hub_url=
    fi
    hub_url=${hub_url:-http://127.0.0.1:8080}
    if [[ -n "$ca_file" ]]; then [[ -f "$ca_file" ]] || die "Cannot read the Hub CA file."; fi
    if [[ -n "$ticket_file" ]]; then
      install -m 0600 "$ticket_file" "$stage/ticket"
    else
      if [[ -z "$token" ]]; then
        ( : </dev/tty ) 2>/dev/null || die "Provide --enrollment-token-file when a terminal is unavailable."
        IFS= read -rsp 'Runner 接入令牌：' token </dev/tty || die "Missing Runner enrollment token."
        printf '\n' >/dev/tty
      fi
      printf '%s\n' "$token" >"$stage/ticket"
      unset token
    fi
  fi
fi

if ! getent passwd "$service" >/dev/null; then
  useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$service"
fi
install -d -m 0755 -o root -g root /etc/deviceavg /opt/deviceavg "$bin_dir"
install -d -m 0750 -o root -g "$service" "$config_dir"
if [[ ! -f "$config_dir/config.json" ]]; then
  args=(init --config "$config_dir/config.json" --data-dir "$data_dir" --update-socket "$socket")
  if [[ "$role" == hub ]]; then
    args+=(--listen "$listen")
    if [[ -n "$tls_cert" ]]; then
      install -m 0640 -o root -g "$service" "$tls_cert" "$config_dir/tls.crt"
      install -m 0640 -o root -g "$service" "$tls_key" "$config_dir/tls.key"
      args+=(--tls-cert "$config_dir/tls.crt" --tls-key "$config_dir/tls.key")
    fi
    if "$secure_cookie"; then args+=(--secure-cookie); fi
    : >"$admin_token_pending"
  else
    args+=(--hub-url "$hub_url" --name "$name" --pool "$pool" --device-model "$device_model" --enrollment-token-file "$stage/ticket")
    if [[ -n "$ca_file" ]]; then
      install -m 0640 -o root -g "$service" "$ca_file" "$config_dir/hub-ca.pem"
      args+=(--ca-file "$config_dir/hub-ca.pem")
    fi
  fi
  "$stage/$service" "${args[@]}"
fi
chown "root:$service" "$config_dir/config.json"
chmod 0640 "$config_dir/config.json"

for component in "$role" updater; do
  binary=$bin_dir/deviceavg-$component
  if [[ ! -e "$binary" ]]; then
    install -m 0755 -o root -g root "$stage/deviceavg-$component" "$binary.new"
    mv -fT "$binary.new" "$binary"
  fi
done

if [[ ! -f "$installer_config" ]]; then
  installed=$("$bin_dir/$service" --version)
  [[ "$installed" =~ $tag_pattern || "$installed" =~ $main_version_pattern ]] ||
    die "The installed component must have a release version."
  key_config=
  if [[ -n "$public_key" ]]; then
    install -m 0644 -o root -g root "$public_key" "$config_dir/release-public.pem"
    key_config="  \"public_key\": \"$config_dir/release-public.pem\","
  fi
  cat >"$installer_config.new" <<EOF
{
  "role": "$role",
  "repo": "$repo",
$key_config
  "socket": "$socket",
  "data_dir": "$update_dir",
  "binary": "$bin_dir/$service",
  "initial_version": "$installed"
}
EOF
  mv -fT "$installer_config.new" "$installer_config"
fi

cat >/etc/systemd/system/"$service".service <<EOF
[Unit]
Description=DeviceAVG $role
Wants=network-online.target $updater_service.service
After=network-online.target $updater_service.service

[Service]
Type=notify
User=$service
Group=$service
ExecStart=$bin_dir/$service serve --config $config_dir/config.json
StateDirectory=$service
StateDirectoryMode=0700
WorkingDirectory=$data_dir
UMask=0077
Restart=on-failure
RestartSec=3
TimeoutStartSec=25
TimeoutStopSec=15
ProtectSystem=strict
ProtectHome=yes
NoNewPrivileges=yes
PrivateTmp=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
KillMode=control-group

[Install]
WantedBy=multi-user.target
EOF
cat >/etc/systemd/system/deviceavg-updater@.service <<'EOF'
[Unit]
Description=DeviceAVG updater for %i
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
User=root
Group=deviceavg-%i
ExecStart=/opt/deviceavg/%i/deviceavg-updater serve --config /etc/deviceavg/%i/updater.json
StateDirectory=deviceavg-updater-%i
StateDirectoryMode=0700
RuntimeDirectory=deviceavg-updater-%i
RuntimeDirectoryMode=0750
UMask=0077
Restart=on-failure
RestartSec=3
TimeoutStopSec=55
ProtectSystem=strict
ReadWritePaths=/opt/deviceavg/%i
ProtectHome=yes
NoNewPrivileges=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
EOF

chmod 0644 /etc/systemd/system/"$service".service /etc/systemd/system/deviceavg-updater@.service
systemctl daemon-reload || die "Could not reload systemd units."
systemctl enable "$updater_service.service" "$service.service" || die "Could not enable DeviceAVG services."
for unit in "$updater_service.service" "$service.service"; do
  if ! systemctl start "$unit" || ! systemctl is-active --quiet "$unit"; then
    systemctl --no-pager --full status "$unit" >&2 || true
    die "Could not start $unit. Run sudo journalctl -u $unit -n 60 --no-pager to see why."
  fi
done
if [[ "$role" == hub ]]; then
  "$stage/deviceavg-updater" hub-install-summary --config "$config_dir/config.json"
else
  printf 'Runner and updater started. Check enrollment in the Hub console or with journalctl -u %s.\n' "$service"
fi
}
