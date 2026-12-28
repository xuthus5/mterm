package plugin

const MaxHistoryPoints = 60

type History struct {
	CPU    []float64
	Memory []float64
	NetRX  []float64
	NetTX  []float64
}

func (h *History) Add(cpuPercent, memoryPercent, netRX, netTX float64) {
	h.CPU = appendBounded(h.CPU, cpuPercent)
	h.Memory = appendBounded(h.Memory, memoryPercent)
	h.NetRX = appendBounded(h.NetRX, netRX)
	h.NetTX = appendBounded(h.NetTX, netTX)
}

func (h *History) Reset() {
	h.CPU = nil
	h.Memory = nil
	h.NetRX = nil
	h.NetTX = nil
}

func (h *History) Clone() History {
	return History{
		CPU: append([]float64(nil), h.CPU...), Memory: append([]float64(nil), h.Memory...),
		NetRX: append([]float64(nil), h.NetRX...), NetTX: append([]float64(nil), h.NetTX...),
	}
}

func appendBounded(values []float64, value float64) []float64 {
	values = append(values, value)
	if len(values) > MaxHistoryPoints {
		values = append([]float64(nil), values[len(values)-MaxHistoryPoints:]...)
	}
	return values
}
