"""门禁: cincc 产出的机器码要在真实 CPU / 模拟器上跑出正确结果。

此前机器码只验证过「能编译」与「字节长得对」:
  * x86_64-windows 有 CI 在本机跑 (windows-pe 作业);
  * aarch64-linux / x86_64-linux 从未在 CI 里真正执行过。

这里的用例: 用 cincc 编一个覆盖算术/循环/数组/字符串/命令行参数/标准输入/
宿主信息的程序, 在对应平台 (x86-64 本机, aarch64 走 qemu-user) 上真跑, 逐行
核对输出与退出码。能跑的环境才运行, 否则 skip (本机 Windows 会全部 skip)。
"""

import os
import platform
import shutil
import subprocess

import pytest

from codecin import cli

CINCC = cli._find_cincc()
needs_cincc = pytest.mark.skipif(CINCC is None, reason='cincc 未构建')

SOURCE = '''
function main() -> int {
    int s = 0
    int i = 1
    while (i <= 10) { s = s + i; i = i + 1 }
    println("sum=" + int_to_str(s))
    println("argc=" + int_to_str(arg_count()))
    println("arg0=" + arg(0))
    println("arg1=" + arg(1))
    string line = input_str()
    println("line=" + line)
    println("arch=" + arch_name())
    println("android=" + int_to_str(is_android()))
    println("cpus>0=" + int_to_str(cpu_count() > 0))
    return 3
}
'''


def _build(workdir, target, source=SOURCE):
    src = os.path.join(workdir, 'probe.cin')
    with open(src, 'w', encoding='utf-8') as f:
        f.write(source)
    out = os.path.join(workdir, 'probe-' + target)
    proc = subprocess.run([CINCC, '-target', target, '-o', out, src],
                          capture_output=True, text=True, encoding='utf-8',
                          errors='replace', timeout=180)
    return proc, out


def _qemu_aarch64():
    for name in ('qemu-aarch64-static', 'qemu-aarch64'):
        p = shutil.which(name)
        if p:
            return p
    return None


def _run_linux_target(exe, runner):
    proc = subprocess.run([runner, exe, 'one', 'two'], input=b'hello\n',
                          capture_output=True, timeout=60)
    return proc.returncode, proc.stdout.decode('utf-8', 'replace').replace('\r\n', '\n')


@needs_cincc
def test_probe_compiles_for_all_four_targets(workdir):
    """探针程序 (含 93–96 / 129–131) 在四个目标上都必须能编译通过。

    执行只在能跑的环境验证 (上面两个用例); 这里保证「四个目标都能编」,
    防止某个目标的实现漏掉某个功能号。
    """
    for target in ('x86_64-linux', 'x86_64-windows', 'aarch64-linux', 'aarch64-darwin'):
        proc, out = _build(workdir, target)
        assert proc.returncode == 0, f'{target}: {proc.stdout}{proc.stderr}'
        assert os.path.isfile(out)


@needs_cincc
def test_x86_64_linux_binary_runs(workdir):
    """本机 x86-64 Linux 直接执行; Windows 宿主则经 WSL 执行。"""
    wsl_prefix = None
    if os.name == 'nt':
        from codecin.wsl import find_wsl, to_linux_path
        wsl_prefix = find_wsl()
        if not wsl_prefix:
            pytest.skip('只在 x86-64 Linux 上执行 (Windows 上也没有可用的 WSL)')
    elif not (os.name == 'posix' and os.uname().sysname == 'Linux'
              and platform.machine().lower() in ('x86_64', 'amd64')):
        pytest.skip('只在 x86-64 Linux 上执行')
    proc, exe = _build(workdir, 'x86_64-linux')
    assert proc.returncode == 0, proc.stderr
    if wsl_prefix is not None:
        from codecin.wsl import to_linux_path
        run = subprocess.run(wsl_prefix + [to_linux_path(exe), 'one', 'two'],
                             input=b'hello\n', capture_output=True, timeout=60)
        code = run.returncode
        got = run.stdout.decode('utf-8', 'replace').replace('\r\n', '\n')
    else:
        code, got = _run_linux_target(exe, exe)
    _check(code, got, 'amd64')


@needs_cincc
def test_aarch64_linux_binary_runs_under_qemu(workdir):
    qemu = _qemu_aarch64()
    if qemu is None:
        pytest.skip('没有 qemu-aarch64, 无法在本机执行 arm64 产物')
    proc, exe = _build(workdir, 'aarch64-linux')
    assert proc.returncode == 0, proc.stderr
    code, got = _run_linux_target(exe, qemu)
    _check(code, got, 'arm64')


def _check(code, got, arch):
    assert code == 3, f'退出码应为 main 的返回值 3, 得到 {code}\n{got}'
    lines = dict(line.split('=', 1) for line in got.strip().splitlines())
    assert lines['sum'] == '55'
    assert lines['argc'] == '2'
    assert lines['arg0'] == 'one'
    assert lines['arg1'] == 'two'
    assert lines['line'] == 'hello'
    assert lines['arch'] == arch
    assert lines['android'] == '0'
    # 引擎里 int_to_str(true) 是 "1" (bool_to_str(true) 才是 "true")
    assert lines['cpus>0'] == '1'


PATH_SOURCE = '''
function main() -> int {
    println(path_join("a", "b"))
    println(path_join("a/", "b"))
    println(path_join("", "b"))
    println(path_join("a", ""))
    println(path_basename("a/b/c.txt"))
    println(path_basename("a/b/"))
    println(path_basename("///"))
    println(path_basename(""))
    println(path_dirname("a/b/c.txt"))
    println(path_dirname("x.txt"))
    println(path_dirname("/a"))
    println(path_dirname("a/b/"))
    println(path_dirname("/"))
    return 0
}
'''


@needs_cincc
def test_x86_64_linux_path_functions_run(workdir):
    """x86_64-linux 路径功能号 (SYS 80-82) 真实执行。

    这份程序的内联机器码超过旧的 8072 字节上限 (曾与 dataAddr 寄存器区
    重叠导致 SIGSEGV), 同时也是 ELF 布局修复的回归用例。
    """
    wsl_prefix = None
    if os.name == 'nt':
        from codecin.wsl import find_wsl, to_linux_path
        wsl_prefix = find_wsl()
        if not wsl_prefix:
            pytest.skip('只在 x86-64 Linux 上执行 (Windows 上也没有可用的 WSL)')
    elif not (os.name == 'posix' and os.uname().sysname == 'Linux'
              and platform.machine().lower() in ('x86_64', 'amd64')):
        pytest.skip('只在 x86-64 Linux 上执行')
    proc, exe = _build(workdir, 'x86_64-linux', PATH_SOURCE)
    assert proc.returncode == 0, proc.stderr
    if wsl_prefix is not None:
        from codecin.wsl import to_linux_path
        run = subprocess.run(wsl_prefix + [to_linux_path(exe)],
                             capture_output=True, timeout=60)
        code = run.returncode
        got = run.stdout.decode('utf-8', 'replace').replace('\r\n', '\n')
    else:
        code, got = _run_linux_target(exe, exe)
    assert code == 0, got
    want = 'a/b\na/b\nb\na\nc.txt\nb\n/\n.\na/b\n.\n/\na\n/\n'
    assert got == want, got
