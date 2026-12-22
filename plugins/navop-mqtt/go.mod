module navop-mqtt

go 1.26.0

require github.com/Ben-guanzhi/dbcore v0.21.0

// W-Q1: the MQTT plugin. Publish is an EMISSION (withheld behind the host's Safe
// Mode); subscribe is an ACQUISITION (the subscription is a reversible row in the
// host's mqtt.subscriptions table). One-way dependency on the host's
// connections.store; no cycle (§6.5).
//
// No replace directive: this module requires dbcore only. It is loaded by the
// host through the plugin registry, not linked against it, so `tablepro-go =>
// ../..` would be inert (it was, until 2026-12-22 - see the health check's
// replace-registry INERT warning).
