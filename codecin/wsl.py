"""Windows 宿主上通过 WSL 运行 Linux ELF 产物。

为什么需要这一层：``wsl.exe`` 存在不代表默认发行版可用。本机注册了两个
发行版——默认的 ``Ubuntu`` 是 WSL1，它的 fstab 挂载坏了，任何命令都会输出
``Failed to mount C:`` 并以非零退出；而 ``Ubuntu-26.04`` 是健康的 WSL2。
裸调 ``wsl -e ...`` 永远落到默认发行版上，于是所有 WSL 用例被误判成
"WSL 不可用"而 skip。这里按下面的顺序探测出一个能真正跑命令的发行版并缓存：

1. 环境变量 ``CODECIN_WSL_DISTRO`` 指定的发行版（若设置了就只用它）；
2. 默认发行版（``wsl -e sh -c 'uname -s'``）；
3. ``wsl -l -q`` 列出的其余发行版，逐个试。

调用方拿到的是命令前缀（例如 ``[wsl.exe, "-d", "Ubuntu-26.04", "-e"]``），
直接拼参数即可。
"""

from __future__ import annotations

import os
import shutil
import subprocess

# (命令前缀, 发行版名)；探测未进行时 prefix 键不存在。
_cache: dict = {}

_TIMEOUT = 30.0


def reset_cache() -> None:
    """清空探测缓存（测试用）。"""
    _cache.clear()


def _decode_names(raw: bytes) -> list[str]:
    """``wsl -l -q`` 输出是 UTF-16LE（带 BOM），也兼容 UTF-8 的旧版本。"""
    if not raw:
        return []
    if b"\x00" in raw:
        text = raw.decode("utf-16-le", errors="ignore")
    else:
        text = raw.decode("utf-8", errors="ignore")
    names = []
    for line in text.replace("\ufeff", "").splitlines():
        name = line.strip()
        if name and name not in names:
            names.append(name)
    return names


def _works(wsl: str, distro: str | None) -> bool:
    argv = [wsl]
    if distro is not None:
        argv += ["-d", distro]
    argv += ["-e", "sh", "-c", "uname -s"]
    try:
        proc = subprocess.run(argv, capture_output=True, text=True,
                              timeout=_TIMEOUT)
    except (OSError, subprocess.SubprocessError):
        return False
    return proc.returncode == 0 and "Linux" in (proc.stdout or "")


def find_wsl() -> list[str] | None:
    """返回一个能真正执行命令的 WSL 前缀；不可用时返回 None。结果会缓存。"""
    if "prefix" in _cache:
        return _cache["prefix"]
    prefix = None
    wsl = shutil.which("wsl") if os.name == "nt" else None
    if wsl:
        forced = os.environ.get("CODECIN_WSL_DISTRO", "").strip()
        if forced:
            if _works(wsl, forced):
                prefix = [wsl, "-d", forced, "-e"]
        elif _works(wsl, None):
            prefix = [wsl, "-e"]
        else:
            names: list[str] = []
            try:
                proc = subprocess.run([wsl, "-l", "-q"], capture_output=True,
                                      timeout=_TIMEOUT)
                names = _decode_names(proc.stdout or b"")
            except (OSError, subprocess.SubprocessError):
                names = []
            for name in names:
                if _works(wsl, name):
                    prefix = [wsl, "-d", name, "-e"]
                    break
    _cache["prefix"] = prefix
    return prefix


def available() -> bool:
    return find_wsl() is not None


def to_linux_path(path: str) -> str:
    """把 ``E:\\a\\b`` 形式的 Windows 路径换成 WSL 里的 ``/mnt/e/a/b``。"""
    if len(path) >= 2 and path[1] == ":":
        return "/mnt/" + path[0].lower() + path[2:].replace("\\", "/")
    return path.replace("\\", "/")
