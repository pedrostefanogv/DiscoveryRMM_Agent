package remotesession

// NetworkFeedback é o que o viewer consegue provar sobre a entrega. Campos de
// versões antigas (rtt por diferença de relógio e bitrate recebido) continuam
// presentes para telemetria, mas NÃO são evidência de congestão.
type NetworkFeedback struct {
	FeedbackVersion int     `json:"feedbackVersion,omitempty"`
	RTTMs           float64 `json:"rttMs,omitempty"`
	RecvKbps        float64 `json:"recvKbps,omitempty"`
	RecvFrames      int     `json:"recvFrames,omitempty"`
	LossPct         float64 `json:"lossPct,omitempty"`
	JitterMs        float64 `json:"jitterMs,omitempty"`
	FrameAgeMs      float64 `json:"frameAgeMs,omitempty"`
	Samples         int     `json:"samples,omitempty"`
}

// HasCongestionEvidence evita que viewer antigo (sem perda/jitter/fila) seja
// interpretado como “zero perda”. Zero só é um resultado válido com amostras.
func (f NetworkFeedback) HasCongestionEvidence() bool {
	return f.FeedbackVersion >= 2 && f.Samples > 0
}
