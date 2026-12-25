"""Unit tests for the AstrBot transport bridge.

AstrBot is not installed in this environment, so the small surface main.py imports is
stubbed before loading the module. That keeps these tests about scheduling and
interruption, not about the AstrBot runtime.
"""

import asyncio
import importlib.util
import sys
import types
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


class _Logger:
    def __getattr__(self, name):
        return lambda *args, **kwargs: None


class _MessageChain:
    def __init__(self):
        self.text = None

    def message(self, text):
        self.text = text
        return self


class _Filter:
    class EventMessageType:
        ALL = "all"

    def event_message_type(self, *args, **kwargs):
        def decorate(function):
            return function

        return decorate


class _Star:
    def __init__(self, context=None):
        self.context = context


def _install_stubs():
    astrbot = types.ModuleType("astrbot")
    api = types.ModuleType("astrbot.api")
    api.AstrBotConfig = dict
    api.logger = _Logger()
    api.message_components = types.SimpleNamespace(
        **{name: type(name, (), {}) for name in ("Plain", "Face", "Reply", "Poke", "Image", "Record", "File")}
    )
    event = types.ModuleType("astrbot.api.event")
    event.AstrMessageEvent = type("AstrMessageEvent", (), {})
    event.MessageChain = _MessageChain
    event.filter = _Filter()
    star = types.ModuleType("astrbot.api.star")
    star.Context = type("Context", (), {})
    star.Star = _Star
    astrbot.api = api
    api.event = event
    api.star = star
    sys.modules.update(
        {"astrbot": astrbot, "astrbot.api": api, "astrbot.api.event": event, "astrbot.api.star": star}
    )


_install_stubs()
_spec = importlib.util.spec_from_file_location("astrbot_chat_agent_main", HERE / "main.py")
bridge = importlib.util.module_from_spec(_spec)
sys.modules[_spec.name] = bridge
_spec.loader.exec_module(bridge)


class _Context:
    def __init__(self, send):
        self.send = send

    async def send_message(self, target, chain):
        return await self.send(target, chain)


def make_main(send=None):
    """A Main instance without __init__'s polling task, with a recording gateway."""
    main = bridge.Main.__new__(bridge.Main)
    main.config = {"enabled": False, "poll_interval_ms": 250}
    main._closing = False
    main._inflight = {}
    main._poll_task = None
    main._delivery_queues = {}
    main._delivery_workers = set()
    main._delivery_epoch = {}
    main._inbound_sequence = 0
    main._latest_message = {}
    main._claimed_deliveries = 0
    main._delivery_slots = None
    main.acks = []
    main.sent = []

    async def default_send(target, chain):
        main.sent.append((target, chain.text))
        return True

    main.context = _Context(send or default_send)

    def fake_request(method, path, payload=None, pull=False):
        if method == "POST":
            main.acks.append((path, payload))
        return 200, None

    main._request = fake_request
    return main


async def settle(main, fragment, timeout=2.0):
    deadline = asyncio.get_running_loop().time() + timeout
    while asyncio.get_running_loop().time() < deadline:
        if any(fragment in path for path, _ in main.acks):
            return True
        await asyncio.sleep(0.01)
    return False


class DeliveryConcurrencyTests(unittest.IsolatedAsyncioTestCase):
    async def test_conversations_do_not_block_each_other(self):
        release = asyncio.Event()

        async def send(target, chain):
            if target == "conv-a":
                await release.wait()
            return True

        main = make_main(send)
        main._dispatch_delivery({"delivery_id": "d-a", "target": "conv-a", "messages": ["a1"]})
        main._dispatch_delivery({"delivery_id": "d-b", "target": "conv-b", "messages": ["b1"]})
        self.assertTrue(await settle(main, "/d-b/"), "conversation B waited behind a slow conversation A")
        self.assertFalse(any("/d-a/" in path for path, _ in main.acks), "the slow conversation finished early")
        release.set()
        self.assertTrue(await settle(main, "/d-a/"))
        for task in list(main._delivery_workers):
            task.cancel()
        await asyncio.gather(*main._delivery_workers, return_exceptions=True)


class DeliveryInterruptionTests(unittest.IsolatedAsyncioTestCase):
    async def test_delayed_claim_and_waiters_are_scoped_to_their_source(self):
        main = make_main()
        main._delivery_slots = asyncio.Semaphore(0)
        before = main._inbound_sequence
        main._latest_message["conv"] = "new"
        main._mark_interrupted("conv")
        for label, extra in [
            ("old", {"source_message_id": "old"}),
            ("legacy", {}),
            ("current", {"source_message_id": "new"}),
            ("reminder", {"proactive": True}),
        ]:
            main._dispatch_delivery({"delivery_id": label, "target": "conv", "messages": [label], **extra}, before)
        main._dispatch_delivery({"delivery_id": "other", "target": "other", "messages": ["other"]}, before)
        await asyncio.sleep(0)
        self.assertGreater(main._claimed_deliveries, sum(q.qsize() for q in main._delivery_queues.values()))
        main._delivery_slots.release()
        await asyncio.wait_for(asyncio.gather(*(q.join() for q in main._delivery_queues.values())), 2)
        self.assertEqual([text for target, text in main.sent if target == "conv"], ["current", "reminder"])
        self.assertIn(("other", "other"), main.sent)
        self.assertEqual(main._claimed_deliveries, 0)
        await main.terminate()

    async def test_first_bubble_interruption_sends_nothing(self):
        class Armed(dict):
            def __setitem__(self, key, value):
                value.set()
                super().__setitem__(key, value)

        main = make_main()
        main._inflight = Armed()
        await main._deliver(
            {"delivery_id": "d-first", "target": "conv", "messages": ["one", "two"], "progress_receipts": True}
        )
        self.assertEqual(main.sent, [], "a bubble was sent after the interruption was already set")
        ack = main.acks[-1][1]
        self.assertEqual(ack["state"], "unknown")
        self.assertEqual((ack["confirmed_bubbles"], ack["planned_bubbles"]), (0, 2))

    async def test_last_bubble_interruption_during_send_is_unknown(self):
        main = make_main()

        async def send(target, chain):
            main.sent.append((target, chain.text))
            main._inflight[target].set()
            return True

        main.context.send = send
        await main._deliver(
            {"delivery_id": "d-last", "target": "conv", "messages": ["only"], "progress_receipts": True}
        )
        self.assertEqual(main.sent, [("conv", "only")])
        ack = main.acks[-1][1]
        self.assertEqual(ack["state"], "unknown")
        self.assertEqual((ack["confirmed_bubbles"], ack["planned_bubbles"]), (1, 1))

    async def test_empty_first_bubble_is_failed_not_unknown(self):
        main = make_main()
        await main._deliver(
            {"delivery_id": "d-empty", "target": "conv", "messages": ["   "], "progress_receipts": True}
        )
        ack = main.acks[-1][1]
        self.assertEqual(ack["state"], "failed")
        self.assertEqual(ack["confirmed_bubbles"], 0)

    async def test_interruption_stops_a_queued_reply_claimed_before_it(self):
        sent, started, allow = [], asyncio.Event(), asyncio.Event()

        async def send(target, chain):
            sent.append(chain.text)
            if chain.text == "one":
                started.set()
                await allow.wait()
            return True

        main = make_main(send)
        main._dispatch_delivery({"delivery_id": "first", "target": "conv", "messages": ["one", "one-tail"], "progress_receipts": True})
        main._dispatch_delivery({"delivery_id": "second", "target": "conv", "messages": ["two"], "progress_receipts": True})
        await asyncio.wait_for(started.wait(), 1)
        main._inflight["conv"].set()
        allow.set()
        await asyncio.wait_for(main._delivery_queues["conv"].join(), 2)
        self.assertEqual(sent, ["one"], "a queued reply claimed before the interruption was still sent")
        acks = {path.split("/")[-2]: payload for path, payload in main.acks}
        self.assertEqual((acks["first"]["state"], acks["first"]["confirmed_bubbles"], acks["first"]["planned_bubbles"]), ("unknown", 1, 2))
        self.assertEqual((acks["second"]["state"], acks["second"]["confirmed_bubbles"], acks["second"]["planned_bubbles"]), ("failed", 0, 1))
        await main.terminate()

    async def test_a_reply_queued_after_the_interruption_is_still_sent(self):
        sent, started, allow = [], asyncio.Event(), asyncio.Event()

        async def send(target, chain):
            sent.append(chain.text)
            if chain.text == "one":
                started.set()
                await allow.wait()
            return True

        main = make_main(send)
        main._dispatch_delivery({"delivery_id": "first", "target": "conv", "messages": ["one"], "progress_receipts": True})
        await asyncio.wait_for(started.wait(), 1)
        main._inflight["conv"].set()
        main._dispatch_delivery({"delivery_id": "fresh", "target": "conv", "messages": ["new"], "progress_receipts": True})
        allow.set()
        await asyncio.wait_for(main._delivery_queues["conv"].join(), 2)
        self.assertEqual(sent, ["one", "new"])
        await main.terminate()


class DeliveryLifecycleTests(unittest.IsolatedAsyncioTestCase):
    async def test_idle_targets_release_their_worker_and_queue(self):
        main = make_main()
        for i in range(40):
            main._dispatch_delivery({"delivery_id": f"d{i}", "target": f"conv{i}", "messages": ["three"], "progress_receipts": True})
        await asyncio.wait_for(
            asyncio.gather(*(q.join() for q in list(main._delivery_queues.values()))), 2
        )
        self.assertEqual(len(main.sent), 40)
        self.assertEqual(len(main._delivery_workers), 0, "idle targets kept their workers")
        self.assertEqual(len(main._delivery_queues), 0, "idle targets kept their queues")


if __name__ == "__main__":
    unittest.main()
