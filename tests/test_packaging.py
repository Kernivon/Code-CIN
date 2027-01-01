"""打包与发布设计门禁。

设计约定:

* sdist 不携带任何平台二进制 —— 原生库与 cincc 由用户安装时 `setup.py` 用
  本机 Go 工具链现场编译 (见 setup.py: BuildPyWithNative);
* PyPI 平台 wheel 携带宿主平台的预编译原生库与预编译 cincc (由
  `.github/workflows/pypi-packages.yml` 构建、由 setup.py 的 build_py 钩子显式装入);
* 内置标准库 `codecin/lib/<name>/src/<name>.cin` 必须随包分发;
* 根目录发布脚本 (`build.sh` / `build.bat`) 只上传 **sdist**; 平台 wheel 由
  PyPI Packages 工作流单独构建上传。
"""

import os
import re

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BINARY_SUFFIX = ('.dll', '.so', '.dylib')

def _read(name):
    with open(os.path.join(ROOT, name), encoding='utf-8') as f:
        return f.read()

def _section(name):
    """取 pyproject.toml 里 ``[name]`` 段的原文 (不含段头)。

    刻意不用 ``tomllib``: 它要 Python 3.11+, 而 CI 的矩阵包含 3.9。
    """
    out, inside = [], False
    for line in _read('pyproject.toml').splitlines():
        stripped = line.strip()
        if stripped.startswith('['):
            inside = stripped == f'[{name}]'
            continue
        if inside:
            out.append(line)
    return '\n'.join(out)

def _package_data_patterns():
    """package-data 段里所有引号内的 glob。"""
    return re.findall(r'"([^"]+)"', _section('tool.setuptools.package-data'))

def test_package_data_lists_stdlib():
    patterns = _package_data_patterns()
    assert any('lib/*.cin' in p for p in patterns), \
        f'内置标准库未列入 package-data: {patterns}'

def test_package_data_has_no_native_binaries():
    """原生库是构建产物, 不能进包 (否则会带错平台/架构的库)。"""
    bad = [p for p in _package_data_patterns() if p.endswith(BINARY_SUFFIX)]
    assert not bad, f'package-data 仍在打包预编译原生库: {bad}'

def test_package_data_excludes_cincc():
    """cincc 由 setup.py 按宿主平台显式装入, package-data 不得误带交叉残留。"""
    excluded = _section('tool.setuptools.exclude-package-data')
    assert '"cincc"' in excluded and '"cincc.exe"' in excluded, \
        f'package-data 未排除 cincc/cincc.exe: {excluded}'

def test_manifest_ships_go_sources_but_not_binaries():
    """sdist 必须带 Go 源码 (安装时要编译), 但不能带预编译库。"""
    text = _read('MANIFEST.in')
    assert 'codecin/native' in text and '*.go' in text, \
        'sdist 缺少 Go 源码, 用户安装时无法编译原生库'
    assert 'build.sh' in text and 'build.ps1' in text, \
        'sdist 缺少原生库构建脚本'
    binaries = [ln for ln in text.splitlines()
                if ln.strip().startswith('include') and
                any(ln.rstrip().endswith(s) for s in BINARY_SUFFIX)]
    assert not binaries, f'MANIFEST.in 仍在打包预编译原生库: {binaries}'
    excludes = [ln.strip() for ln in text.splitlines()
                if ln.strip().startswith('global-exclude')]
    assert any('cincc' in ln for ln in excludes), \
        'MANIFEST.in 未把预编译 cincc 排除出 sdist'

def test_license_uses_spdx_string():
    """旧的 { text = "MIT" } 表格写法已弃用, 2027-02 起不再受支持。"""
    project = _section('project')
    assert re.search(r'^license\s*=\s*"', project, re.M), \
        'project.license 必须使用 SPDX 字符串写法'
    assert not re.search(r'^license\s*=\s*\{', project, re.M), \
        'project.license 不能再用 { text = ... } 表格写法'
    requires = _section('build-system')
    assert 'setuptools>=77' in requires, \
        'SPDX license 写法需要 setuptools>=77'

def test_publish_scripts_upload_sdist_only():
    """发布脚本不能上传 wheel, 否则安装时的原生库编译会被跳过。"""
    for name in ('build.sh', 'build.bat'):
        text = _read(name)
        assert 'python -m build --sdist' in text, \
            f'{name} 未显式构建 sdist'
        uploads = [ln.strip() for ln in text.splitlines()
                   if 'upload' in ln and 'dist/' in ln]
        assert uploads, f'{name} 里找不到上传命令'
        for line in uploads:
            assert 'dist/*.tar.gz' in line, \
                f'{name} 上传了非 sdist 产物: {line}'

def test_setup_hook_installs_built_library():
    text = _read('setup.py')
    assert '_install_built_libs' in text, \
        'setup.py 必须把编译出的原生库拷进安装目录 (它不在 package-data 里)'
    assert 'build_native_lib()' in text, \
        'setup.py 必须在构建时编译原生库'

def test_setup_packages_precompiled_cincc():
    """setup.py 必须按宿主平台把预编译 cincc 装入 wheel。"""
    text = _read('setup.py')
    assert 'CINCC_NAMES' in text and 'cincc.exe' in text, \
        'setup.py 缺少宿主平台 cincc 清单'
    assert '预编译 cincc 已安装到' in text, \
        'setup.py 未把预编译 cincc 复制进 build_lib'

def test_native_build_scripts_build_cincc():
    """构建脚本在生成原生库的同时生成预编译 cincc。"""
    for name in ('codecin/native/build.sh', 'codecin/native/build.ps1'):
        text = _read(name)
        assert 'cmd/cincc' in text and '-trimpath' in text, \
            f'{name} 未构建预编译 cincc'
    termux = _read(os.path.join('script', 'install_termux.sh'))
    assert 'cmd/cincc' in termux, 'Termux 安装脚本未构建 cincc'

def test_pypi_workflow_ships_and_verifies_cincc():
    """PyPI 平台 wheel 必须带 cincc, sdist 必须排除 cincc。"""
    text = _read(os.path.join('.github', 'workflows', 'pypi-packages.yml'))
    assert 'codecin/native/cincc' in text and 'codecin/native/cincc.exe' in text, \
        'pypi-packages.yml 未校验宿主平台的预编译 cincc'
    assert 'cinccs' in text and '预编译 cincc' in text, \
        'pypi-packages.yml 缺少预编译 cincc 校验步骤'

def test_setup_hint_matches_native_only_architecture():
    """v5.9.0 起没有解释器回退: 安装提示必须说清「缺原生库 = 无法执行」。"""
    text = _read('setup.py')
    assert '回退纯 Python' not in text, \
        'setup.py 又在承诺纯 Python 回退 (解释器已于 v5.9.0 删除)'
    assert '无法执行' in text, \
        'setup.py 缺少 Go 时必须说明后果: 程序无法执行'
    assert '_report_native_status' in text, \
        'setup.py 必须在安装收尾汇报原生引擎可用性'

def test_native_loader_has_no_pure_python_fallback_promise():
    """`get_engine()` 返回 None 是「不可用」而非「降级」, docstring 不能写反。"""
    text = _read(os.path.join('codecin', 'native.py'))
    assert '(纯 Python 回退)' not in text, \
        'codecin/native.py 的 docstring 仍在承诺纯 Python 回退'
