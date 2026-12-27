#!/usr/bin/env bash
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LUA_SRC="$DIR/src/mudcast.lua"
XML_OUT="$DIR/mudcast.xml"
CONFIG_LUA="$DIR/config.lua"
PKG_OUT="$DIR/mudcast.mpackage"

if [[ ! -f "$LUA_SRC" ]]; then
  echo "error: missing Lua source at $LUA_SRC" >&2
  exit 1
fi
if [[ ! -f "$CONFIG_LUA" ]]; then
  echo "error: missing config.lua at $CONFIG_LUA" >&2
  exit 1
fi

# Generate MudletPackage XML from src/mudcast.lua and validate well-formedness.
python3 -I - "$LUA_SRC" "$XML_OUT" <<'PY'
import sys
import xml.etree.ElementTree as ET
from xml.sax.saxutils import escape

lua_path, xml_path = sys.argv[1], sys.argv[2]
with open(lua_path, "r", encoding="utf-8") as f:
    lua_code = f.read()

escaped_lua = escape(lua_code, {"'": "&#39;", '"': "&#34;"})

xml_doc = f"""<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE MudletPackage>
<MudletPackage version="1.001">
\t<TriggerPackage>
\t\t<TriggerGroup isActive="yes" isFolder="yes" isTempTrigger="no" isMultiline="no" isPerlSlashGOption="no" isColorizerTrigger="no" isFilterTrigger="no" isSoundTrigger="no" isColorTrigger="no" isColorTriggerFg="no" isColorTriggerBg="no">
\t\t\t<name>MUDcast</name>
\t\t\t<script></script>
\t\t\t<triggerType>0</triggerType>
\t\t\t<conditonLineDelta>0</conditonLineDelta>
\t\t\t<mStayOpen>0</mStayOpen>
\t\t\t<mCommand></mCommand>
\t\t\t<packageName></packageName>
\t\t\t<mFgColor>#ff0000</mFgColor>
\t\t\t<mBgColor>#ffff00</mBgColor>
\t\t\t<mSoundFile></mSoundFile>
\t\t\t<colorTriggerFgColor>#000000</colorTriggerFgColor>
\t\t\t<colorTriggerBgColor>#000000</colorTriggerBgColor>
\t\t\t<regexCodeList />
\t\t\t<regexCodePropertyList />
\t\t\t<Trigger isActive="yes" isFolder="no" isTempTrigger="no" isMultiline="no" isPerlSlashGOption="no" isColorizerTrigger="no" isFilterTrigger="no" isSoundTrigger="no" isColorTrigger="no" isColorTriggerFg="no" isColorTriggerBg="no">
\t\t\t\t<name>MUDcast line capture</name>
\t\t\t\t<script>mudcast.onLine()</script>
\t\t\t\t<triggerType>0</triggerType>
\t\t\t\t<conditonLineDelta>0</conditonLineDelta>
\t\t\t\t<mStayOpen>0</mStayOpen>
\t\t\t\t<mCommand></mCommand>
\t\t\t\t<packageName></packageName>
\t\t\t\t<mFgColor>#ff0000</mFgColor>
\t\t\t\t<mBgColor>#ffff00</mBgColor>
\t\t\t\t<mSoundFile></mSoundFile>
\t\t\t\t<colorTriggerFgColor>#000000</colorTriggerFgColor>
\t\t\t\t<colorTriggerBgColor>#000000</colorTriggerBgColor>
\t\t\t\t<regexCodeList>
\t\t\t\t\t<string>^(.*)$</string>
\t\t\t\t</regexCodeList>
\t\t\t\t<regexCodePropertyList>
\t\t\t\t\t<integer>1</integer>
\t\t\t\t</regexCodePropertyList>
\t\t\t</Trigger>
\t\t</TriggerGroup>
\t</TriggerPackage>
\t<TimerPackage />
\t<AliasPackage>
\t\t<AliasGroup isActive="yes" isFolder="yes">
\t\t\t<name>MUDcast</name>
\t\t\t<script></script>
\t\t\t<command></command>
\t\t\t<packageName></packageName>
\t\t\t<regex></regex>
\t\t\t<Alias isActive="yes" isFolder="no">
\t\t\t\t<name>mc / mudcast</name>
\t\t\t\t<script>mudcast.command(matches[2])</script>
\t\t\t\t<command></command>
\t\t\t\t<packageName></packageName>
\t\t\t\t<regex>(?i)^(?:mc|mudcast)(?:\\s+(.*\\S))?\\s*$</regex>
\t\t\t</Alias>
\t\t</AliasGroup>
\t</AliasPackage>
\t<ActionPackage />
\t<ScriptPackage>
\t\t<ScriptGroup isActive="yes" isFolder="yes">
\t\t\t<name>MUDcast</name>
\t\t\t<packageName></packageName>
\t\t\t<script></script>
\t\t\t<eventHandlerList />
\t\t\t<Script isActive="yes" isFolder="no">
\t\t\t\t<name>mudcast</name>
\t\t\t\t<packageName></packageName>
\t\t\t\t<script>{escaped_lua}</script>
\t\t\t\t<eventHandlerList />
\t\t\t</Script>
\t\t</ScriptGroup>
\t</ScriptPackage>
\t<KeyPackage />
\t<HelpPackage>
\t\t<helpURL />
\t</HelpPackage>
</MudletPackage>
"""

with open(xml_path, "w", encoding="utf-8", newline="\n") as f:
    f.write(xml_doc)

# Parse back to guarantee well-formed XML
ET.parse(xml_path)
PY

# Deterministic archive: fixed order, timestamps and modes, no compression
# (stored entries do not depend on the local zlib version).
python3 -I - "$CONFIG_LUA" "$XML_OUT" "$PKG_OUT" <<'PY'
import sys
import zipfile

config, xml, out = sys.argv[1:4]
with zipfile.ZipFile(out, "w") as z:
    for name, path in (("config.lua", config), ("mudcast.xml", xml)):
        item = zipfile.ZipInfo(name, date_time=(2020, 1, 1, 0, 0, 0))
        item.create_system = 3
        item.external_attr = 0o100644 << 16
        with open(path, "rb") as f:
            z.writestr(item, f.read())
PY

echo "Built $PKG_OUT ($(wc -c < "$PKG_OUT") bytes)"
