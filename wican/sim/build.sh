#!/bin/sh
# Builds wican-flash-sim: the Berry VM and the script engine's flash binding
# files from a meatpi-components checkout with the flash bindings
# (meatpiHQ/meatpi-components#18), on this computer's C compiler.
#
#   wican/sim/build.sh <meatpi-components> <cjson dir> [out]
#
# <cjson dir> holds cJSON.c and cJSON.h (a wican-fw build has them under
# managed_components/espressif__cjson/cJSON).
set -eu
mc=${1:?meatpi-components checkout}/components
cj=${2:?cJSON folder}
out=${3:-$(dirname "$0")/wican-flash-sim}
here=$(cd "$(dirname "$0")" && pwd)
se=$mc/script_engine
berry=$mc/berry
cc=${CC:-cc}
$cc -std=gnu11 -O2 -w -o "$out" \
  -I"$here/include" -I"$se" -I"$se/include" -I"$berry/src" -I"$berry/default" -I"$berry/generate" -I"$cj" \
  "$here/sim.c" \
  "$se/script_engine_flash_bind.c" "$se/script_engine_flash_bind_data.c" "$se/script_engine_flash_bind_run.c" \
  "$se/script_engine_tp_core.c" "$se/script_engine_flash_core.c" \
  "$berry"/src/*.c "$berry/default/be_port.c" "$berry/default/be_modtab.c" \
  "$cj/cJSON.c" -lm
echo "$out"
