#!/usr/bin/env python3
"""群机器人示例：往机器人所在的群里推送，开了签名校验时带上签名。只用标准库，Python 3.8 以上。

群主或群管理员在群设置里添加机器人，得到地址和签名密钥。然后设置环境变量，运行 python3 robot.py：

  IM_HOOK         机器人的完整地址，如 https://im.example.local/hooks/robot/…；拿到地址的人就能往群里发，不要外传
  IM_CA           根证书文件（PEM），从 http://服务器/ca/root.pem 下载；不要关掉证书校验
  IM_HOOK_SECRET  签名密钥，没有开签名校验时不填
  IM_HOOK_FORMAT  添加机器人时选的格式：native（本系统，默认）、wecom（企业微信）、dingtalk（钉钉）
"""
import base64
import hashlib
import hmac
import json
import os
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

TEXT = "db-01 磁盘使用率超过 90%，请值班人员处理。"
DETAIL = "### 磁盘使用率 **已恢复**\n- 主机：db-01\n- 当前：71%"
MESSAGES = {
    "native": [
        {"kind": "text", "content": {"text": TEXT}, "mention_employee_nos": ["IT0002"]},
        {"kind": "markdown", "content": {"title": "磁盘使用率已恢复", "text": DETAIL}},
        {"kind": "link", "content": {"title": "查看监控", "url": "https://monitor.example.local/alert/123"}},
        {"kind": "card", "content": {"title": "磁盘使用率", "status": {"text": "严重", "tone": "bad"}, "fields": [{"label": "主机", "value": "db-01"}]}},
    ],
    "wecom": [
        {"msgtype": "text", "text": {"content": TEXT, "mentioned_list": ["IT0002"]}},
        {"msgtype": "markdown", "markdown": {"content": DETAIL}},
    ],
    "dingtalk": [
        {"msgtype": "text", "text": {"content": TEXT}, "at": {"atUserIds": ["IT0002"]}},
        {"msgtype": "markdown", "markdown": {"title": "磁盘使用率已恢复", "text": DETAIL}},
    ],
}


def signed(url, secret):
    """在地址后面加上时间和签名；每次发送都要重新算，5 分钟内有效。"""
    ts = str(round(time.time() * 1000))
    digest = hmac.new(secret.encode(), ("%s\n%s" % (ts, secret)).encode(), hashlib.sha256).digest()
    return url + "?" + urllib.parse.urlencode({"timestamp": ts, "sign": base64.b64encode(digest).decode()})


def push(url, secret, tls, message):
    """推送一条，返回消息 ID。超过每分钟 20 条时等一会儿再试一次。"""
    for last in (False, True):
        req = urllib.request.Request(signed(url, secret) if secret else url, json.dumps(message).encode(), {"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=10, context=tls) as resp:
                return json.load(resp)["message_id"]
        except urllib.error.HTTPError as e:
            if e.code != 429 or last:
                sys.exit("推送失败：%d %s" % (e.code, json.loads(e.read())["errmsg"]))
            time.sleep(int(e.headers.get("Retry-After") or 3))


def main():
    tls = ssl.create_default_context(cafile=os.environ["IM_CA"])
    for message in MESSAGES[os.environ.get("IM_HOOK_FORMAT", "native")]:
        print(push(os.environ["IM_HOOK"], os.environ.get("IM_HOOK_SECRET"), tls, message))


if __name__ == "__main__":
    try:
        main()
    except KeyError as e:
        sys.exit("没有设置环境变量，或没有这种格式：%s" % e)
    except OSError as e:
        sys.exit("推送失败：%s" % e)
