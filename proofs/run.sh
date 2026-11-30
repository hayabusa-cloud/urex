#!/bin/sh
# ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
# Use of this source code is governed by a MIT-style license in LICENSE.
set -eu
cd -- "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
if [ "$#" -eq 0 ]; then set -- lake build; fi
exec elan run "$(cat lean-toolchain)" "$@"
