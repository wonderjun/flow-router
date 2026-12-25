#!/usr/bin/env bash
set -euo pipefail

export LC_ALL=C

TAG="${RELEASE_TAG:-${GITHUB_REF_NAME:-}}"
case "$TAG" in
  *-*)
    echo "跳过预发布版本 $TAG"
    exit 0
    ;;
esac

TOKEN="${GITEE_TOKEN:-}"
O="${GITEE_OWNER:-}"
R="${GITEE_REPO:-}"
if [ -z "$TOKEN" ]; then
  echo "错误：GITEE_TOKEN 不能为空" >&2
  exit 1
fi
if [ -z "$O" ] || [ -z "$R" ]; then
  echo "错误：GITEE_OWNER 和 GITEE_REPO 不能为空" >&2
  exit 1
fi
if [ -z "$TAG" ]; then
  echo "错误：RELEASE_TAG 或 GITHUB_REF_NAME 不能为空" >&2
  exit 1
fi
if [ -z "${GITHUB_REPOSITORY:-}" ]; then
  echo "错误：GITHUB_REPOSITORY 不能为空" >&2
  exit 1
fi

BASE="${GITEE_API_BASE:-https://gitee.com/api/v5}"
GITEE_BRANCH="${GITEE_BRANCH:-main}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

gh release download "$TAG" --repo "$GITHUB_REPOSITORY" --dir "$tmp" --clobber

shopt -s nullglob
has_files=0
for path in "$tmp"/*; do
  if [ -f "$path" ]; then
    has_files=1
    break
  fi
done
if [ "$has_files" -eq 0 ]; then
  echo "错误：release $TAG 没有可同步的资产" >&2
  exit 1
fi

existing_json=""
existing_names=""
# 只把 404 当作「release 不存在」；其他状态码或网络失败（000）一律中止，
# 避免 Gitee 抖动时误走创建分支。查询带上 token，非公开仓库也能访问。
# 响应存为临时目录内的点文件，不会被下面的 "$tmp"/* 上传遍历命中。
status="$(curl -sS -o "$tmp/.gitee-release.json" -w '%{http_code}' --get \
  "$BASE/repos/$O/$R/releases/tags/$TAG" --data-urlencode "access_token=$TOKEN" || true)"
status="${status:-000}"
case "$status" in
  200)
    # Gitee 对不存在的 tag 返回 200 + null（而非 404）：只有带 id 的对象才算已存在，
    # 否则落到下方新建分支。真正的错误对象（无 id 的 object）仍按解析失败报错。
    body="$(cat "$tmp/.gitee-release.json")"
    case "$(printf '%s' "$body" | jq -r 'type' 2>/dev/null || true)" in
      object) existing_json="$body" ;;
      null) ;;
      *)
        echo "错误：Gitee release $TAG 查询响应无法识别（HTTP 200）：$body" >&2
        exit 1
        ;;
    esac
    ;;
  404) ;;
  *)
    echo "错误：查询 Gitee release $TAG 失败（HTTP $status）" >&2
    exit 1
    ;;
esac

if [ -n "$existing_json" ]; then
  ID="$(printf '%s' "$existing_json" | jq -r '.id')"
  if [ -z "$ID" ] || [ "$ID" = "null" ]; then
    echo "错误：无法从 Gitee release 响应解析 id" >&2
    exit 1
  fi
  names="$(printf '%s' "$existing_json" | jq -r '.assets[]?.name')"
  if [ -n "$names" ]; then
    existing_names=$'\n'"$names"$'\n'
  fi
  echo "复用已存在的 Gitee release：$TAG (id=$ID)"
else
  notes="$(gh release view "$TAG" --repo "$GITHUB_REPOSITORY" --json body --jq .body)"
  created_json="$(curl -fsS -X POST "$BASE/repos/$O/$R/releases" \
    --data-urlencode "access_token=$TOKEN" \
    --data-urlencode "tag_name=$TAG" \
    --data-urlencode "name=$TAG" \
    --data-urlencode "body=$notes" \
    --data-urlencode "target_commitish=$GITEE_BRANCH" \
    --data-urlencode "prerelease=false")"
  ID="$(printf '%s' "$created_json" | jq -r '.id')"
  if [ -z "$ID" ] || [ "$ID" = "null" ]; then
    echo "错误：无法从新建 Gitee release 响应解析 id" >&2
    exit 1
  fi
  echo "已创建 Gitee release：$TAG (id=$ID)"
fi

upload_file() {
  local path="$1"
  local name="${path##*/}"
  local delays=(2 4 8)
  local attempt=0
  while [ "$attempt" -le 3 ]; do
    if [ "$attempt" -gt 0 ]; then
      sleep "${delays[$((attempt - 1))]}"
    fi
    if curl -fsS -X POST "$BASE/repos/$O/$R/releases/$ID/attach_files" \
      -F "access_token=$TOKEN" -F "file=@$path" > /dev/null; then
      echo "上传成功：$name（第 $((attempt + 1)) 次尝试）"
      return 0
    fi
    echo "上传失败：$name（第 $((attempt + 1)) 次尝试）" >&2
    attempt=$((attempt + 1))
  done
  echo "上传最终失败，放弃：$name" >&2
  return 1
}

for phase in assets manifests; do
  for path in "$tmp"/*; do
    [ -f "$path" ] || continue
    name="${path##*/}"
    case "$name" in
      update-*.json) is_manifest=1 ;;
      *) is_manifest=0 ;;
    esac
    if [ "$phase" = "assets" ] && [ "$is_manifest" -eq 1 ]; then
      continue
    fi
    if [ "$phase" = "manifests" ] && [ "$is_manifest" -eq 0 ]; then
      continue
    fi

    if [ -n "$existing_names" ] && [[ "$existing_names" == *$'\n'"$name"$'\n'* ]]; then
      echo "跳过已存在的同名资产：$name"
      continue
    fi
    upload_file "$path"
  done
done

echo "https://gitee.com/$O/$R/releases/tag/$TAG"
