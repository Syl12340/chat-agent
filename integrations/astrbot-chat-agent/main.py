# SPDX-License-Identifier: AGPL-3.0-or-later
"""Transport-only AstrBot bridge for chat-agent.

This plugin deliberately stops AstrBot's local LLM pipeline for admitted
messages. chat-agent remains the sole owner of conversations, memory, tools and
model calls; AstrBot only normalizes and delivers platform messages.
"""

from __future__ import annotations

import asyncio
import hashlib
import hmac
import json
import time
from datetime import datetime, timezone
from sys import maxsize
from urllib.error import HTTPError
from urllib.parse import quote
from urllib.request import Request, urlopen

from astrbot.api import AstrBotConfig, logger
from astrbot.api import message_components as components
from astrbot.api.event import AstrMessageEvent, MessageChain, filter
from astrbot.api.star import Context, Star


MAX_DELIVERY_WORKERS = 32
MAX_DELIVERY_BACKLOG = 64


class _InterruptFlag(asyncio.Event):
    """Interrupt flag for one delivery.

    Setting it means a newer inbound message arrived for this conversation. It also
    advances the conversation's sequence, so replies that were already queued before
    that message become stale and must not be sent.
    """

    def __init__(self, on_set):
        super().__init__()
        self._on_set = on_set

    def set(self):
        if not self.is_set():
            self._on_set()
        super().set()


def _message_segments(chain):
    segments = []
    attachments = 0
    has_quote = False
    text_budget = 48_000
    for part in chain:
        if len(segments) >= 24:
            break
        if isinstance(part, components.Plain):
            text = part.text.encode()[:text_budget].decode(errors="ignore")
            text_budget -= len(text.encode())
            for start in range(0, len(text), 2000):
                segment = text[start:start + 2000]
                if segment.strip() and len(segments) < 24:
                    segments.append({"type": "text", "text": segment})
        elif isinstance(part, components.Face):
            segments.append({"type": "emoji", "text": f"[QQ 表情 {part.id}]"})
        elif isinstance(part, components.Reply) and not has_quote:
            message_id = str(part.id).strip()
            if message_id and len(message_id.encode()) <= 512:
                segments.append({"type": "quote", "message_id": message_id})
                has_quote = True
        elif isinstance(part, components.Poke):
            segments.append({"type": "poke"})
        elif isinstance(part, (components.Image, components.Record, components.File)):
            kind, label = "image", "图片"
            if isinstance(part, components.Record):
                kind, label = "voice", "语音"
            elif isinstance(part, components.File):
                kind, label = "file", "文件"
            # File.file may download synchronously. Only forward an existing
            # public HTTPS reference for CA's usual attachment fetch path.
            references = (part.url,) if kind == "file" else (part.url, part.file)
            url = next((ref for ref in references if isinstance(ref, str)
                        and ref.startswith("https://") and len(ref.encode()) <= 4096), None)
            if url and attachments < 8:
                attachment = {"url": url}
                if kind == "file" and part.name:
                    attachment["filename"] = str(part.name)[:200]
                segments.append({"type": kind, "attachment": attachment})
                attachments += 1
            else:
                segments.append({"type": "text", "text": f"[{label}无法通过此渠道读取]"})
    return segments


class Main(Star):
    def __init__(self, context: Context, config: AstrBotConfig):
        super().__init__(context)
        self.context = context
        self.config = config
        self._closing = False
        self._inflight = {}
        self._poll_task = None
        self._delivery_queues = {}
        self._delivery_workers = set()
        self._delivery_epoch = {}
        self._inbound_sequence = 0
        self._latest_message = {}
        self._claimed_deliveries = 0
        self._delivery_slots = None
        if self.config.get("enabled", False):
            self._poll_task = asyncio.create_task(self._poll_deliveries())

    def _settings(self):
        base = str(self.config.get("base_url", "")).rstrip("/")
        secret = str(self.config.get("secret", ""))
        if not base.startswith(("http://127.0.0.1:", "http://localhost:", "https://")):
            raise ValueError("base_url must be loopback HTTP or HTTPS")
        if len(secret) < 32:
            raise ValueError("gateway secret must contain at least 32 characters")
        return base, secret

    @staticmethod
    def _signature(secret: str, body: bytes) -> str:
        return "sha256=" + hmac.new(secret.encode(), body, hashlib.sha256).hexdigest()

    def _request(self, method: str, path: str, payload=None, pull=False):
        base, secret = self._settings()
        body = b"" if payload is None else json.dumps(payload, ensure_ascii=False, separators=(",", ":"), sort_keys=True).encode()
        headers = {"Accept": "application/json"}
        if pull:
            headers["X-Chat-Agent-Gateway-Token"] = secret
        else:
            headers["Content-Type"] = "application/json"
            headers["X-Chat-Agent-Signature"] = self._signature(secret, body)
        request = Request(base + path, data=body if method != "GET" else None, headers=headers, method=method)
        try:
            with urlopen(request, timeout=15) as response:
                raw = response.read(256 * 1024)
                return response.status, json.loads(raw) if raw else None
        except HTTPError as error:
            raw = error.read(256 * 1024)
            try:
                value = json.loads(raw) if raw else None
            except Exception:
                value = None
            return error.code, value

    @filter.event_message_type(filter.EventMessageType.ALL, priority=maxsize)
    async def forward_to_chat_agent(self, event: AstrMessageEvent):
        if not self.config.get("enabled", False):
            return
        platform = str(event.get_platform_name())
        allowed = {str(item) for item in self.config.get("allowed_platforms", [])}
        if platform not in allowed:
            return
        kind = "group" if event.get_group_id() else "private"
        if kind == "group" and not self.config.get("allow_groups", False):
            return
        text = str(event.get_message_str() or "").strip()
        message = event.message_obj
        chain = getattr(message, "message", None) or []
        rich = any(isinstance(part, (components.Image, components.Record, components.File,
                                     components.Face, components.Reply, components.Poke)) for part in chain)
        segments = _message_segments(chain) if rich or not text else []
        if not text and not segments:
            return

        # Claim response ownership before the network call. If the response is
        # lost after CA accepted the event, falling through to AstrBot's LLM
        # would create two independent assistants in one conversation.
        event.stop_event()
        timestamp = int(getattr(message, "timestamp", 0) or time.time())
        message_id = str(getattr(message, "message_id", "") or "").strip()
        if not message_id:
            body_identity = json.dumps(segments, ensure_ascii=False, sort_keys=True) if segments else text
            stable = "\0".join((event.unified_msg_origin, event.get_sender_id(), str(timestamp), body_identity))
            message_id = "fallback-" + hashlib.sha256(stable.encode()).hexdigest()
        payload = {
            "version": 1,
            "platform": platform,
            "account_id": f"{event.get_platform_id()}:{event.get_self_id()}",
            "conversation_kind": kind,
            "conversation_id": str(event.unified_msg_origin),
            "sender_id": str(event.get_sender_id()),
            "sender_name": str(event.get_sender_name() or ""),
            "message_id": message_id,
            "text": text,
            "occurred_at": datetime.fromtimestamp(timestamp, timezone.utc).isoformat().replace("+00:00", "Z"),
        }
        if segments:
            payload.update(version=2, text="", segments=segments)
        try:
            target = payload["conversation_id"]
            if self._latest_message.get(target) != message_id:
                self._latest_message[target] = message_id
                active = self._inflight.get(target)
                if active is not None and not active.is_set():
                    active.set()
                else:
                    self._mark_interrupted(target)
            status, response = await asyncio.to_thread(self._request, "POST", "/hooks/astrbot/v1/events", payload)
            reply = response.get("reply") if isinstance(response, dict) else None
            if reply:
                yield event.plain_result(str(reply))
            elif status not in (202, 204):
                yield event.plain_result("chat-agent 暂时没有接收这条消息，请稍后查看应用内状态。")
        except Exception as error:
            logger.error(f"chat-agent gateway submit failed: {type(error).__name__}")
            yield event.plain_result("chat-agent 网关暂时不可用；为避免重复回复，本条没有转交 AstrBot 内置模型。")

    async def _poll_deliveries(self):
        interval = max(250, min(5000, int(self.config.get("poll_interval_ms", 800)))) / 1000
        while not self._closing:
            try:
                # Claiming more work than the bridge can hold only turns deliveries
                # into claim timeouts. Stop claiming while the queues are full.
                # Count work held by a worker waiting for a send slot or an ACK,
                # including deliveries already removed from their target queue.
                if self._claimed_deliveries >= MAX_DELIVERY_BACKLOG:
                    await asyncio.sleep(interval)
                    continue
                claim_started = self._inbound_sequence
                status, delivery = await asyncio.to_thread(self._request, "GET", "/hooks/astrbot/v1/deliveries/next", None, True)
                if status == 200 and isinstance(delivery, dict):
                    self._dispatch_delivery(delivery, claim_started)
                elif status not in (204,):
                    await asyncio.sleep(max(interval, 2))
                    continue
            except asyncio.CancelledError:
                return
            except Exception as error:
                logger.error(f"chat-agent gateway poll failed: {type(error).__name__}")
                await asyncio.sleep(max(interval, 2))
                continue
            await asyncio.sleep(interval)

    def _dispatch_delivery(self, delivery, claim_started=None):
        # One ordered queue per conversation, driven by its own worker: a slow
        # multi-bubble delivery or an ACK retry in one chat must not stop polling or
        # hold up every other conversation. A global semaphore bounds the workers.
        target = str(delivery.get("target", ""))
        delivery = dict(delivery)
        # A GET started before an interruption can return after it. New hosts
        # identify the triggering message, old hosts get the pre-GET watermark.
        source = delivery.get("source_message_id")
        delivery["_epoch"] = self._inbound_sequence if source or claim_started is None else claim_started
        queue = self._delivery_queues.get(target)
        if queue is None:
            queue = asyncio.Queue()
            self._delivery_queues[target] = queue
            task = asyncio.create_task(self._delivery_worker(target, queue))
            self._delivery_workers.add(task)
            task.add_done_callback(self._delivery_workers.discard)
        queue.put_nowait(delivery)
        self._claimed_deliveries += 1

    def _mark_interrupted(self, target):
        self._inbound_sequence += 1
        self._delivery_epoch[target] = self._inbound_sequence

    def _delivery_is_stale(self, delivery):
        # A scheduled reminder is its own promise and is not an answer to the message
        # the user just interrupted.
        if delivery.get("proactive"):
            return False
        target = str(delivery.get("target", ""))
        source = delivery.get("source_message_id")
        latest = self._latest_message.get(target)
        if source and latest and source != latest:
            return True
        epoch = delivery.get("_epoch")
        if epoch is None:
            return False
        return epoch < self._delivery_epoch.get(target, 0)

    async def _delivery_worker(self, target, queue):
        try:
            while True:
                try:
                    delivery = queue.get_nowait()
                except asyncio.QueueEmpty:
                    # Idle target: retire the worker and forget its queue. No await
                    # happened since the last get, so a dispatch cannot have raced us.
                    if self._delivery_queues.get(target) is queue:
                        del self._delivery_queues[target]
                    self._delivery_workers.discard(asyncio.current_task())
                    return
                try:
                    if self._delivery_is_stale(delivery):
                        await self._discard_stale(delivery)
                        continue
                    if self._delivery_slots is None:
                        self._delivery_slots = asyncio.Semaphore(MAX_DELIVERY_WORKERS)
                    async with self._delivery_slots:
                        if self._delivery_is_stale(delivery):
                            await self._discard_stale(delivery)
                        else:
                            await self._deliver(delivery)
                finally:
                    self._claimed_deliveries -= 1
                    queue.task_done()
        except asyncio.CancelledError:
            return

    async def _discard_stale(self, delivery):
        """A reply claimed before a newer inbound message. Nothing was sent: settle it
        as failed with zero confirmed bubbles so it never goes out later."""
        delivery_id = str(delivery.get("delivery_id", ""))
        messages = delivery.get("messages", [])
        if not delivery_id:
            return
        receipt = {"delivery_id": delivery_id, "state": "failed"}
        if delivery.get("progress_receipts") and isinstance(messages, list) and messages:
            receipt.update(confirmed_bubbles=0, planned_bubbles=len(messages))
        await self._post_ack(delivery_id, receipt)

    async def _post_ack(self, delivery_id, receipt):
        path = f"/hooks/astrbot/v1/deliveries/{quote(delivery_id, safe='')}/ack"
        for delay in (0, 1, 3):
            if delay:
                await asyncio.sleep(delay)
            try:
                status, _ = await asyncio.to_thread(self._request, "POST", path, receipt)
                if 200 <= status < 300:
                    return
                if status < 500 and status not in (408, 429):
                    logger.warning(f"chat-agent gateway rejected ack: HTTP {status}")
                    return
            except Exception as error:
                logger.error(f"chat-agent gateway ack failed: {type(error).__name__}")
        logger.warning("chat-agent gateway ack was not confirmed")

    async def _deliver(self, delivery):
        delivery_id = str(delivery.get("delivery_id", ""))
        target = str(delivery.get("target", ""))
        messages = delivery.get("messages", [])
        state = "sent"
        sent = 0
        interrupted = _InterruptFlag(lambda: self._mark_interrupted(target))
        if not delivery.get("proactive"):
            self._inflight[target] = interrupted
        try:
            if not delivery_id or not target or not isinstance(messages, list) or not messages:
                raise ValueError("invalid delivery")
            for text in messages:
                if not isinstance(text, str) or not text.strip():
                    raise ValueError("invalid delivery message")
                if interrupted.is_set():
                    state = "unknown"
                    break
                if sent:
                    try:
                        await asyncio.wait_for(interrupted.wait(), timeout=min(1.8, 0.45 + 0.025 * len(text)))
                    except asyncio.TimeoutError:
                        pass
                if interrupted.is_set():
                    state = "unknown"
                    break
                accepted = await self.context.send_message(target, MessageChain().message(text))
                if accepted is False:
                    state = "unknown" if sent else "failed"
                    break
                sent += 1
                if interrupted.is_set():
                    # The last bubble can be interrupted while it is being sent too.
                    state = "unknown"
        except ValueError as error:
            logger.error(f"chat-agent gateway delivery invalid: {type(error).__name__}")
            state = "unknown" if sent else "failed"
        except Exception as error:
            logger.error(f"chat-agent gateway delivery uncertain: {type(error).__name__}")
            state = "unknown"
        finally:
            if self._inflight.get(target) is interrupted:
                self._inflight.pop(target, None)
        if not delivery_id:
            return
        receipt = {"delivery_id": delivery_id, "state": state}
        if delivery.get("progress_receipts") and isinstance(messages, list) and messages:
            receipt.update(confirmed_bubbles=sent, planned_bubbles=len(messages))
        await self._post_ack(delivery_id, receipt)

    async def terminate(self):
        self._closing = True
        workers = [task for task in self._delivery_workers if not task.done()]
        for task in workers:
            task.cancel()
        if self._poll_task is not None:
            self._poll_task.cancel()
        for task in ([self._poll_task] if self._poll_task is not None else []) + workers:
            try:
                await task
            except asyncio.CancelledError:
                pass
