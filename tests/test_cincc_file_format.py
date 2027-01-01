"""cincc 四个目标的产物格式识别门禁。

* ``codecin.cbackend.inspect_binary`` 必须识别并校验 ELF / PE / Mach-O;
* 系统 ``file`` 命令也应把它们识别为对应架构的可执行文件 (有该命令时)。

不依赖 C 交叉编译器; 只依赖本地预编译/已构建的 cincc。
"""

import os
import shutil
import subprocess

import pytest

from codecin import aot, cbackend, cli

CINCC = cli._find_cincc()
needs_cincc = pytest.mark.skipif(CINCC is None, reason='cincc 未构建')

SOURCE = '''function main() -> int {
    println("format")
    return 0
}
'''

TARGETS = ('x86_64-linux', 'aarch64-linux',
           'x86_64-windows', 'aarch64-darwin')

# file 不同版本的措辞略有差异, 这里只校验稳定片段。
FILE_PATTERNS = {
    'x86_64-linux': ('ELF 64-bit LSB executable', 'x86-64',
                     'statically linked'),
    'aarch64-linux': ('ELF 64-bit LSB executable', 'ARM aarch64',
                      'statically linked'),
    'x86_64-windows': ('PE32+ executable', 'x86-64'),
    'aarch64-darwin': ('Mach-O 64-bit', 'arm64', 'executable'),
}


def _build(workdir, target):
    src = os.path.join(workdir, 'format.cin')
    with open(src, 'w', encoding='utf-8') as f:
        f.write(SOURCE)
    out = os.path.join(workdir, 'format-' + target)
    proc = subprocess.run([CINCC, '-target', target, '-o', out, src],
                          capture_output=True, text=True, encoding='utf-8',
                          errors='replace', timeout=180)
    assert proc.returncode == 0, f'{target}: {proc.stdout}{proc.stderr}'
    assert os.path.isfile(out)
    return out


def _file_command():
    """返回可调用的 file 命令前缀以及路径转换函数; 没有则 None。"""
    exe = shutil.which('file')
    if exe:
        return [exe], (lambda p: p)
    if os.name == 'nt':
        from codecin.wsl import find_wsl, to_linux_path
        wsl = find_wsl()
        if wsl:
            probe = subprocess.run(wsl + ['sh', '-c', 'command -v file'],
                                   capture_output=True, timeout=30)
            if probe.returncode == 0:
                return wsl + ['file'], to_linux_path
    return None


@needs_cincc
def test_inspect_binary_recognizes_cincc_outputs(workdir):
    """inspect_binary 对四个 cincc 目标都能通过格式/架构校验。"""
    for target in TARGETS:
        out = _build(workdir, target)
        info = cbackend.inspect_binary(out, target)
        if target.endswith('-linux'):
            assert info['format'] == 'elf'
            assert info['machine'] in (62, 183)
        elif target == 'x86_64-windows':
            assert info['format'] == 'pe'
            assert info['machine'] == 0x8664
        else:
            assert info['format'] == 'macho'
            assert info['machine'] == 0x0100000C
    # 目标平台与实际格式不匹配时必须报错, 防止 inspect_binary 退化成只认 magic。
    out = _build(workdir, 'x86_64-windows')
    with pytest.raises(ValueError):
        cbackend.inspect_binary(out, 'aarch64-linux')


@needs_cincc
def test_file_command_recognizes_cincc_outputs(workdir):
    """系统 file 命令能把四个目标识别为对应架构的可执行文件。"""
    file_cmd = _file_command()
    if file_cmd is None:
        pytest.skip('本机与 WSL 都没有 file 命令')
    prefix, to_path = file_cmd
    for target in TARGETS:
        out = _build(workdir, target)
        proc = subprocess.run(prefix + [to_path(out)], capture_output=True,
                              text=True, encoding='utf-8', errors='replace',
                              timeout=60)
        assert proc.returncode == 0, f'{target}: {proc.stderr}'
        described = proc.stdout.strip()
        for pat in FILE_PATTERNS[target]:
            assert pat.lower() in described.lower(), \
                f'{target} 的 file 识别缺少 {pat!r}: {described}'


@needs_cincc
def test_build_exe_verify_handles_darwin_cincc(workdir, capsys):
    """--build-exe 自动 cincc 后端 + --build-verify 对 Mach-O 也成立。"""
    src = os.path.join(workdir, 'macho.cin')
    with open(src, 'w', encoding='utf-8') as f:
        f.write(SOURCE)
    out = os.path.join(workdir, 'macho.out')
    rc = cli.main([src, '--build-exe', out,
                   '--build-target', 'darwin/arm64', '--build-verify'])
    assert rc == 0
    assert os.path.isfile(out)
    info = cbackend.inspect_binary(out, 'darwin/arm64')
    assert info['format'] == 'macho'


@needs_cincc
def test_build_exe_default_host_uses_cincc(workdir, capsys):
    """默认 --build-exe (backend=auto) 对 .cin 走 cincc, 并可通过 --build-verify。"""
    src = os.path.join(workdir, 'host.cin')
    with open(src, 'w', encoding='utf-8') as f:
        f.write(SOURCE)
    goos = aot.parse_target(aot.host_target())[0]
    out = os.path.join(workdir, 'hostprog' + aot.exe_suffix(goos))
    rc = cli.main([src, '--build-exe', out, '--build-verify'])
    assert rc == 0
    assert os.path.isfile(out)
    assert '后端 cincc' in capsys.readouterr().out
    info = cbackend.inspect_binary(out, aot.host_target())
    assert info['bits'] == 64
