package utils

const NodeStateReasonCodeKey = "_state_reason_code"

const (
	NodeSkipReasonProtocolFilter = "protocol_filter"
	NodeSkipReasonRegionFilter   = "region_filter"
	NodeSkipReasonPortInvalid    = "port_invalid"
	NodeSkipReasonUnknown        = "unknown"
)

// NormalizeNodeSkipReason 只接受四个精确小写字符串，其余类型与值一律归 unknown。
func NormalizeNodeSkipReason(raw any) string {
	reason, ok := raw.(string)
	if !ok {
		return NodeSkipReasonUnknown
	}
	switch reason {
	case NodeSkipReasonProtocolFilter, NodeSkipReasonRegionFilter, NodeSkipReasonPortInvalid, NodeSkipReasonUnknown:
		return reason
	default:
		return NodeSkipReasonUnknown
	}
}

// NewSkipReasons 返回固定四键全零的新 map，调用方各自持有独立副本。
func NewSkipReasons() map[string]int {
	return map[string]int{
		NodeSkipReasonProtocolFilter: 0,
		NodeSkipReasonRegionFilter:   0,
		NodeSkipReasonPortInvalid:    0,
		NodeSkipReasonUnknown:        0,
	}
}
