#!/usr/bin/env python3
"""json_format 插件：格式化 JSON 字符串。

协议：stdin 读参数 JSON，stdout 写 {"output": ...} 或 {"error": ...}。
"""
import json
import sys


def main() -> None:
    raw = sys.stdin.read()
    try:
        args = json.loads(raw)
    except json.JSONDecodeError as e:
        print(json.dumps({"error": f"invalid input args: {e}"}, ensure_ascii=False))
        return

    text = args.get("json", "")
    try:
        obj = json.loads(text)
    except json.JSONDecodeError as e:
        print(json.dumps({"error": f"invalid json: {e}"}, ensure_ascii=False))
        return

    print(json.dumps({"output": json.dumps(obj, indent=2, sort_keys=True, ensure_ascii=False)}, ensure_ascii=False))


if __name__ == "__main__":
    main()
