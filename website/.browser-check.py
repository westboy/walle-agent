#!/usr/bin/env python3
"""用本机 Edge/Chrome 的 CDP 检查主页布局、交互与控制台错误。"""

from __future__ import annotations

import base64
import json
import os
import socket
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

import websocket

ROOT = Path(__file__).resolve().parent


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


PORT = free_port()
CDP_PORT = free_port()
while CDP_PORT == PORT:
    CDP_PORT = free_port()


def edge_path() -> str:
    candidates = [
        r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe",
        r"C:\Program Files\Microsoft\Edge\Application\msedge.exe",
        r"C:\Program Files\Google\Chrome\Application\chrome.exe",
        r"C:\Program Files (x86)\Google\Chrome\Application\chrome.exe",
    ]
    for candidate in candidates:
        if os.path.exists(candidate):
            return candidate
    raise SystemExit("未找到 Edge 或 Chrome，跳过浏览器检查。")


def wait_http(url: str, timeout: float = 15.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=0.5) as response:
                if response.status < 500:
                    return
        except Exception:
            time.sleep(0.1)
    raise SystemExit(f"服务未就绪：{url}")


def main() -> int:
    server = subprocess.Popen(
        ["python", "-m", "http.server", str(PORT), "--bind", "127.0.0.1", "--directory", str(ROOT)],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    profile = tempfile.TemporaryDirectory(prefix="walle-site-browser-", ignore_cleanup_errors=True)
    browser = subprocess.Popen(
        [
            edge_path(),
            "--headless=new",
            "--disable-gpu",
            "--no-first-run",
            "--no-default-browser-check",
            "--disable-background-networking",
            "--disable-background-timer-throttling",
            "--disable-renderer-backgrounding",
            "--disable-backgrounding-occluded-windows",
            f"--remote-debugging-port={CDP_PORT}",
            f"--user-data-dir={profile.name}",
            "about:blank",
        ],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )

    ws = None
    try:
        wait_http(f"http://127.0.0.1:{PORT}/")
        wait_http(f"http://127.0.0.1:{CDP_PORT}/json/version")
        with urllib.request.urlopen(f"http://127.0.0.1:{CDP_PORT}/json/list", timeout=3) as response:
            targets = json.load(response)
        target = next((item for item in targets if item.get("type") == "page"), targets[0])
        ws = websocket.create_connection(target["webSocketDebuggerUrl"], timeout=15, suppress_origin=True)
        next_id = 0
        events: list[dict] = []

        def call(method: str, params: dict | None = None) -> dict:
            nonlocal next_id
            next_id += 1
            request_id = next_id
            ws.send(json.dumps({"id": request_id, "method": method, "params": params or {}}))
            while True:
                message = json.loads(ws.recv())
                if message.get("id") == request_id:
                    return message
                events.append(message)

        def evaluate(expression: str):
            expr = expression.strip()
            if expr.startswith("() =>") or expr.startswith("function"):
                expr = f"({expr})()"
            result = call("Runtime.evaluate", {"expression": expr, "returnByValue": True, "awaitPromise": True})
            if "exceptionDetails" in result:
                raise RuntimeError(result["exceptionDetails"])
            return result.get("result", {}).get("result", {}).get("value")

        def wait_ready() -> None:
            deadline = time.time() + 15
            last_state = None
            while time.time() < deadline:
                try:
                    last_state = evaluate("({ ready: document.readyState, hero: Boolean(document.querySelector('.hero')), url: location.href })")
                    if last_state.get("ready") == "complete" and last_state.get("hero"):
                        time.sleep(0.9)
                        return
                except Exception as exc:
                    last_state = str(exc)
                time.sleep(0.1)
            raise RuntimeError(f"页面加载超时：{last_state}")

        def set_viewport(width: int, height: int, mobile: bool = False) -> None:
            call("Emulation.setDeviceMetricsOverride", {
                "width": width,
                "height": height,
                "deviceScaleFactor": 1,
                "mobile": mobile,
                "screenWidth": width,
                "screenHeight": height,
            })
            call("Emulation.setFocusEmulationEnabled", {"enabled": True})

        def navigate() -> None:
            result = call("Page.navigate", {"url": f"http://127.0.0.1:{PORT}/"})
            if "errorText" in result.get("result", {}):
                raise RuntimeError(result["result"]["errorText"])
            wait_ready()

        def screenshot(name: str) -> str:
            result = call("Page.captureScreenshot", {"format": "png", "captureBeyondViewport": False})
            path = Path(tempfile.gettempdir()) / f"walle-{name}.png"
            path.write_bytes(base64.b64decode(result["result"]["data"]))
            return str(path)

        call("Page.enable")
        call("Runtime.enable")
        call("Log.enable")
        set_viewport(1440, 900)
        navigate()

        report: dict[str, object] = {"viewports": [], "screenshots": [], "interaction": {}, "errors": []}
        for width, height, mobile in [(1440, 900, False), (1024, 768, False), (768, 1024, True), (390, 844, True)]:
            set_viewport(width, height, mobile)
            call("Page.reload", {"ignoreCache": True})
            wait_ready()
            metrics = evaluate("""() => {
              const hero = document.querySelector('.hero');
              const canvas = document.querySelector('#core-canvas');
              const ctx = canvas.getContext('2d');
              const data = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
              let painted = 0;
              for (let i = 3; i < data.length; i += 4000) if (data[i] > 0) painted += 1;
              const box = (selector) => {
                const rect = document.querySelector(selector).getBoundingClientRect();
                return { x: Math.round(rect.x), y: Math.round(rect.y), width: Math.round(rect.width), height: Math.round(rect.height) };
              };
              return {
                viewport: innerWidth,
                scrollWidth: document.documentElement.scrollWidth,
                bodyScrollWidth: document.body.scrollWidth,
                heroHeight: Math.round(hero.getBoundingClientRect().height),
                canvasPaintedSamples: painted,
                title: document.querySelector('h1').innerText,
                titleBox: box('h1'),
                coreBox: box('.core-ui'),
                dockBox: box('.command-dock'),
                hudBox: box('.run-hud'),
              };
            }""")
            metrics["overflow"] = metrics["scrollWidth"] > width + 1 or metrics["bodyScrollWidth"] > width + 1
            report["viewports"].append(metrics)
            if width in (1440, 390):
                report["screenshots"].append(screenshot(f"hero-{width}"))

        set_viewport(1440, 900, False)
        call("Page.bringToFront")
        core_box = evaluate("""() => {
          const rect = document.querySelector('.core-trigger').getBoundingClientRect();
          return { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 };
        }""")
        call("Input.dispatchMouseEvent", {"type": "mousePressed", "x": core_box["x"], "y": core_box["y"], "button": "left", "clickCount": 1})
        call("Input.dispatchMouseEvent", {"type": "mouseReleased", "x": core_box["x"], "y": core_box["y"], "button": "left", "clickCount": 1})
        evaluate("new Promise(resolve => setTimeout(resolve, 3900))")
        report["interaction"]["run"] = evaluate("""() => ({
          state: document.querySelector('.hero').dataset.runState,
          status: document.querySelector('[data-run-status]').textContent,
          core: document.querySelector('[data-core-state]').textContent,
          progress: document.querySelector('[data-run-hud]').style.getPropertyValue('--progress'),
          button: document.querySelector('[data-run-button-label]').textContent,
          doneStages: document.querySelectorAll('.hud-stage.is-done').length,
        })""")

        report["interaction"]["themeBefore"] = evaluate("document.documentElement.dataset.theme")
        evaluate("document.querySelector('.theme-toggle').click()")
        report["interaction"]["themeAfter"] = evaluate("document.documentElement.dataset.theme")
        report["interaction"]["lightOverflow"] = evaluate("document.documentElement.scrollWidth > innerWidth + 1")
        report["screenshots"].append(screenshot("hero-light"))

        set_viewport(390, 844, True)
        call("Page.reload", {"ignoreCache": True})
        wait_ready()
        evaluate("document.querySelector('.menu-toggle').click()")
        report["interaction"]["mobileNavOpen"] = evaluate("!document.querySelector('#mobile-nav').hidden")
        evaluate("document.querySelector('.menu-toggle').click()")

        call("Emulation.setEmulatedMedia", {"features": [{"name": "prefers-reduced-motion", "value": "reduce"}]})
        call("Page.reload", {"ignoreCache": True})
        wait_ready()
        report["interaction"]["reducedMotion"] = evaluate("""() => ({
          matches: matchMedia('(prefers-reduced-motion: reduce)').matches,
          jsRevealDisabled: !document.documentElement.classList.contains('js'),
          canvasPainted: (() => {
            const canvas = document.querySelector('#core-canvas');
            const data = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height).data;
            for (let i = 3; i < data.length; i += 4000) if (data[i] > 0) return true;
            return false;
          })(),
        })""")

        for event in events:
            if event.get("method") == "Runtime.exceptionThrown":
                details = event["params"]["exceptionDetails"]
                exception = details.get("exception", {})
                description = exception.get("description") or details.get("text", "runtime exception")
                report["errors"].append(description if isinstance(description, str) else json.dumps(description, ensure_ascii=False))
            elif event.get("method") == "Log.entryAdded" and event["params"]["entry"].get("level") == "error":
                report["errors"].append(event["params"]["entry"].get("text", "log error"))
            elif event.get("method") == "Runtime.consoleAPICalled" and event["params"].get("type") == "error":
                report["errors"].append("console.error")

        report["errors"] = sorted(set(report["errors"]))
        print(json.dumps(report, ensure_ascii=False, indent=2))
        failed = any(item["overflow"] for item in report["viewports"]) or bool(report["errors"])
        failed = failed or report["interaction"]["run"].get("state") != "done"
        failed = failed or report["interaction"]["run"].get("doneStages") != 4
        failed = failed or not report["interaction"]["mobileNavOpen"]
        failed = failed or report["interaction"].get("lightOverflow", False)
        failed = failed or not report["interaction"]["reducedMotion"].get("canvasPainted")
        return 1 if failed else 0
    finally:
        if ws is not None:
            ws.close()
        browser.terminate()
        server.terminate()
        if os.name == "nt":
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(browser.pid)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        try:
            browser.wait(timeout=5)
        except subprocess.TimeoutExpired:
            browser.kill()
        try:
            server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            server.kill()
        profile.cleanup()


if __name__ == "__main__":
    raise SystemExit(main())
