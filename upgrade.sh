#!/bin/sh
# 按级别升级版本号（默认 patch，支持 major / minor / patch）并推送 tag。
# 仅依赖 POSIX sh + git，同时支持 Linux(GNU coreutils) 与 macOS(BSD/Apple)。
#
# 与旧版的区别：
#   - 不再使用 `sort -V`（非 POSIX，老版本 macOS/BSD sort 不支持）
#   - 不再使用 `[[ =~ ]]` / BASH_REMATCH（bash 专有）
#   - 不再使用反引号
#   - 处理前导零，避免算术展开把 08/09 当八进制报错
#   - 只推送本次新建的 tag，而不是 `git push --tags`（避免把其他本地 tag 一并推上去）

set -e

die() {
    echo "$1" >&2
    exit 1
}

usage() {
    cat <<'EOF'
用法: upgrade.sh [major|minor|patch]

按指定级别升级版本号并推送对应 tag，不传参数时默认 patch：
  major  升级主版本号，次版本号与修订号归零 (vX.Y.Z -> v(X+1).0.0)
  minor  升级次版本号，修订号归零 (vX.Y.Z -> vX.(Y+1).0)
  patch  升级修订号 (vX.Y.Z -> vX.Y.(Z+1))

若仓库尚无 vX.Y.Z 格式的 tag，则以 v0.0.0 为基准计算。
EOF
}

bump_level=${1:-patch}
case $bump_level in
    -h | --help | help)
        usage
        exit 0
        ;;
    major | minor | patch) ;;
    *)
        usage >&2
        die "不支持的版本级别: ${bump_level}（可选 major|minor|patch）"
        ;;
esac

# detect_module 从 go.mod 的 module 指令读取模块路径。
# 优先读取 git 仓库根目录下的 go.mod，否则回退当前目录；解析失败返回 1。
detect_module() {
    _gomod=""
    _root=$(git rev-parse --show-toplevel 2>/dev/null || pwd)
    if [ -f "$_root/go.mod" ]; then
        _gomod="$_root/go.mod"
    elif [ -f "go.mod" ]; then
        _gomod="go.mod"
    else
        return 1
    fi

    # 取第一条合法的 module 指令，忽略注释/空行；tr 去掉 CRLF 中的 \r。
    _module=$(sed -n 's/^[[:space:]]*module[[:space:]][[:space:]]*\([^[:space:]]*\).*/\1/p' "$_gomod" | head -n 1 | tr -d '\r')
    [ -n "$_module" ] || return 1
    printf '%s' "$_module"
}

MODULE=$(detect_module) || die "无法从 go.mod 读取 module 路径"

# normalize 去掉前导零，避免 $((08)) 这类八进制解析错误。
# 单独成函数是因为 POSIX sh 没有 10# 语法。
normalize() {
    _n=$1
    while :; do
        case $_n in
            0?*) _n=${_n#0} ;;
            *) break ;;
        esac
    done
    printf '%s' "$_n"
}

# split_version 校验并拆分 vX.Y.Z，成功时设置 MAJOR/MINOR/PATCH，失败返回 1。
split_version() {
    _v=${1#v}

    # 先粗筛：只允许数字和点，且不能有连续/首尾的点
    case $_v in
        '' | .* | *. | *..* | *[!0-9.]*) return 1 ;;
    esac

    _old_ifs=$IFS
    IFS=.
    # set -f 关闭路径名展开，避免段内出现通配符时被展开
    set -f
    # shellcheck disable=SC2086
    set -- $_v
    set +f
    IFS=$_old_ifs

    [ $# -eq 3 ] || return 1

    for _seg in "$@"; do
        case $_seg in
            '' | *[!0-9]*) return 1 ;;
        esac
    done

    MAJOR=$(normalize "$1")
    MINOR=$(normalize "$2")
    PATCH=$(normalize "$3")
    return 0
}

# version_gt: $1 大于 $2 时返回 0
version_gt() {
    split_version "$1" || return 1
    _a_major=$MAJOR
    _a_minor=$MINOR
    _a_patch=$PATCH

    split_version "$2" || return 1
    _b_major=$MAJOR
    _b_minor=$MINOR
    _b_patch=$PATCH

    if [ "$_a_major" -ne "$_b_major" ]; then
        [ "$_a_major" -gt "$_b_major" ]
        return
    fi
    if [ "$_a_minor" -ne "$_b_minor" ]; then
        [ "$_a_minor" -gt "$_b_minor" ]
        return
    fi
    [ "$_a_patch" -gt "$_b_patch" ]
}

# 找出最大的 vX.Y.Z tag。用 shell 逐个比较，不依赖 sort -V。
find_latest_version() {
    _latest=""
    for _tag in $(git tag); do
        split_version "$_tag" || continue
        if [ -z "$_latest" ] || version_gt "$_tag" "$_latest"; then
            _latest=$_tag
        fi
    done
    printf '%s' "$_latest"
}

git rev-parse --git-dir >/dev/null 2>&1 || die "当前目录不是 git 仓库"

current_version=$(find_latest_version)
if [ -n "$current_version" ]; then
    split_version "$current_version" || die "无法解析版本号: $current_version"
    echo "当前版本号: $current_version"
else
    echo "未找到 vX.Y.Z 格式的 tag，以 v0.0.0 为基准计算"
    MAJOR=0
    MINOR=0
    PATCH=0
fi

echo "升级级别: $bump_level"
case $bump_level in
    major) new_version="v$((MAJOR + 1)).0.0" ;;
    minor) new_version="v${MAJOR}.$((MINOR + 1)).0" ;;
    patch) new_version="v${MAJOR}.${MINOR}.$((PATCH + 1))" ;;
esac

# 先确认目标 tag 在本地和远端都不存在，再创建。
# 顺序很重要：先建 tag 再发现推送被拒，会在本地留下一个孤儿 tag。
if git rev-parse -q --verify "refs/tags/$new_version" >/dev/null 2>&1; then
    die "tag $new_version 已存在于本地，请先确认版本号"
fi
if git ls-remote --exit-code --tags origin "refs/tags/$new_version" >/dev/null 2>&1; then
    die "tag $new_version 已存在于远端 origin，请先确认版本号（可执行 git fetch --tags 同步）"
fi

git tag "$new_version"
git push origin "$new_version" || {
    # 推送失败时回滚本地 tag，避免留下与远端不一致的孤儿 tag
    git tag -d "$new_version" >/dev/null 2>&1 || true
    die "推送 $new_version 失败，已回滚本地 tag"
}

# go list 只是验证模块可被解析，失败不应让已推送的 tag 回滚
if command -v go >/dev/null 2>&1; then
    go list -m "${MODULE}@${new_version}" || echo "提示: go list 校验失败（tag 已推送，可稍后重试）" >&2
else
    echo "提示: 未找到 go，跳过模块校验" >&2
fi

if [ -n "$current_version" ]; then
    echo "版本已从 $current_version 升级到 $new_version"
else
    echo "已创建初始版本 $new_version"
fi
