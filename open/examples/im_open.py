#!/usr/bin/env python3
"""开放接口示例：给一个人发出全部类型的消息，更新卡片，撤回一条；填了群 ID 时再往群里发一张卡片。

只用标准库，Python 3.8 以上。运行前先请系统管理员在后台“应用与机器人”登记应用：勾选发消息、上传文件、读取通讯录，
可见范围包含接收人，IP 白名单里有这台机器。然后设置环境变量，运行 python3 im_open.py：

  IM_URL          服务器地址，如 https://im.example.local
  IM_CA           根证书文件（PEM），从 http://服务器/ca/root.pem 下载；不要关掉证书校验
  IM_APP_ID       应用 ID
  IM_APP_SECRET   应用密钥，不要写进脚本，也不要放在命令行里
  IM_EMPLOYEE_NO  接收人的工号
  IM_GROUP_ID     群的会话 ID，可以不填；要先由系统管理员加进“可发消息的群”

Client 可以直接搬进自己的程序：令牌快到期时自动换新，限频、网络中断和服务暂不可用时等一会儿再试。
"""
import json
import os
import ssl
import struct
import sys
import time
import urllib.error
import urllib.request
import uuid
import zlib


class ApiError(Exception):
    """接口返回的失败；只按 code 判断，msg 可以直接写进日志，反馈问题时提供 request_id。"""

    def __init__(self, status, body, wait):
        self.status, self.code, self.wait = status, body.get("code", ""), wait
        super().__init__("%d %s：%s（%s）" % (status, self.code, body.get("msg", ""), body.get("request_id", "")))


class Client:
    TRIES = 5  # 最多试几次

    def __init__(self, url, ca, app_id, app_secret):
        self.base = url.rstrip("/") + "/open/v1"
        self.credentials = {"app_id": app_id, "app_secret": app_secret}
        self.tls = ssl.create_default_context(cafile=ca)
        self.token, self.renew_at = None, 0.0

    def call(self, method, path, body=None):
        """调一个接口，返回响应体。body 是要转成 JSON 的内容。"""
        data = None if body is None else json.dumps(body).encode()
        return self._send(method, path, data, "application/json")

    def upload(self, name, content):
        """上传一个文件（不超过 100 MB），返回 file_id；只能在本应用发的消息里用。"""
        boundary = uuid.uuid4().hex
        head = '--%s\r\nContent-Disposition: form-data; name="name"\r\n\r\n%s\r\n--%s\r\nContent-Disposition: form-data; name="file"; filename="file"\r\n\r\n'
        data = (head % (boundary, name, boundary)).encode() + content + ("\r\n--%s--\r\n" % boundary).encode()
        return self._send("POST", "/files", data, "multipart/form-data; boundary=" + boundary)["file_id"]

    def send(self, to, kind, content, request_id=None):
        """发一条消息。重试时用同一个 request_id，不会重复发出；有业务编号时最好自己给，如 inspect-20270111-0942-db01。"""
        return self.call("POST", "/messages", {"request_id": request_id or uuid.uuid4().hex, "to": to, "kind": kind, "content": content})

    def _send(self, method, path, data, content_type):
        for left in range(self.TRIES - 1, -1, -1):
            try:
                return self._once(method, path, data, {"Content-Type": content_type, "Authorization": "Bearer " + self._token()})
            except ApiError as e:
                if e.code == "unauthorized" and left:  # 令牌提前失效：换一个再试
                    self.token = None
                elif e.status in (429, 500, 503) and left:
                    time.sleep(e.wait)
                else:
                    raise
            except OSError as e:  # 连不上、中途断开，例如正在主备切换；证书不对的重试也没用
                if not left or isinstance(getattr(e, "reason", None), ssl.SSLCertVerificationError):
                    raise
                time.sleep(3)

    def _token(self):
        if not self.token or time.time() > self.renew_at:
            got = self._once("POST", "/auth/token", json.dumps(self.credentials).encode(), {"Content-Type": "application/json"})
            self.token, self.renew_at = got["access_token"], time.time() + got["expires_in"] - 600  # 剩 10 分钟时换新
        return self.token

    def _once(self, method, path, data, headers):
        req = urllib.request.Request(self.base + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=60, context=self.tls) as resp:
                return json.load(resp)
        except urllib.error.HTTPError as e:
            try:
                body = json.loads(e.read())
            except ValueError:
                body = {}
            raise ApiError(e.code, body, int(e.headers.get("Retry-After") or 3)) from None


def picture(width=320, height=120):
    """画一张 PNG：左边绿色，右边灰色。"""
    row = b"\0" + b"\x30\xa4\x6c" * (width * 7 // 10) + b"\xd9\xd9\xd9" * (width - width * 7 // 10)

    def chunk(kind, body):
        return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body))

    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(row * height)) + chunk(b"IEND", b"")


def card(status, tone, value):
    return {
        "title": "数据库主机磁盘使用率",
        "status": {"text": status, "tone": tone},
        "fields": [{"label": "主机", "value": "db-01"}, {"label": "当前", "value": value}, {"label": "时间", "value": time.strftime("%H:%M:%S")}],
        "buttons": [{"text": "查看详情", "url": "https://monitor.example.local/alert/123"}],
    }


def main():
    im = Client(os.environ["IM_URL"], os.environ["IM_CA"], os.environ["IM_APP_ID"], os.environ["IM_APP_SECRET"])
    number = os.environ["IM_EMPLOYEE_NO"]
    user = im.call("POST", "/contacts/users/resolve", {"id_type": "employee_no", "values": [number]})["items"][0]["user_id"]
    if user is None:
        sys.exit("找不到工号 %s：没有这个人、已停用，或不在应用的可见范围内" % number)
    who = im.call("GET", "/contacts/users/%d" % user)
    print("发给", who["name"], "、".join(d["name"] for d in who["depts"]))
    to = {"type": "user", "id": user}

    shot, report = im.upload("巡检截图.png", picture()), im.upload("夜间备份报告.txt", "db-01 正常，耗时 42 分钟\n".encode())
    im.send(to, "text", {"text": "夜间全量备份完成：db-01，耗时 42 分钟，共 186 GB。"})
    im.send(to, "markdown", {"title": "巡检日报", "text": "### 巡检日报\n\n- **db-01**：正常\n- **db-02**：`/data` 使用率 71%\n\n> 详细数据见附件"})
    im.send(to, "link", {"title": "巡检周报", "desc": "第 3 周：告警 2 次，均已恢复", "url": "https://monitor.example.local/weekly/3", "image": {"id": shot}})
    im.send(to, "image", {"file": {"id": shot}})
    im.send(to, "file", {"file": {"id": report}})
    alert = im.send(to, "card", card("严重", "bad", "/data 磁盘使用率 92%"))
    im.call("PUT", "/cards/" + alert["message_id"], {"card": card("已恢复", "ok", "/data 磁盘使用率 71%")})

    wrong = im.send(to, "text", {"text": "这一条发错了，马上撤回"})
    im.call("POST", "/messages/%s/recall" % wrong["message_id"])

    if os.environ.get("IM_GROUP_ID"):
        im.send({"type": "group", "id": int(os.environ["IM_GROUP_ID"])}, "card", card("严重", "bad", "/data 磁盘使用率 92%"))
    print("全部发出")


if __name__ == "__main__":
    try:
        main()
    except KeyError as e:
        sys.exit("没有设置环境变量 %s，说明见本文件开头" % e)
    except (ApiError, OSError) as e:
        sys.exit("失败：%s" % e)
