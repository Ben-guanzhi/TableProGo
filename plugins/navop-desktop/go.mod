module navop-desktop

go 1.26.0

require github.com/Ben-guanzhi/dbcore v0.21.0

// W-D1: the remote-desktop plugin. RDP is an EMISSION (mstsc is spawned; the only
// compensatable part is the .rdp file the HOST writes and whose deletion the host
// tracks as the effect inverse). VNC is an ACQUISITION: frames ride the channel.
//
// No replace directive: this module requires dbcore only. See navop-mqtt for why
// the old `tablepro-go => ../..` was inert.
