#!/usr/bin/env python3
"""从任意工作目录运行即可打开中文向导，使用 --help 查看自动化命令。"""

import sys

if __name__ == "__main__":
    if sys.version_info < (3, 10):
        sys.exit("请安装 Python 3.10 或更新版本。")
    from migration.cli import main

    sys.exit(main())
