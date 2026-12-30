package plugin

const MaxHistoryPoints = 60

type History struct {
	CPU      []float64
	Memory   []float64
	Swap     []float64
	Load     []float64
	Disk     []float64
	NetRX    []float64
	NetTX    []float64
	NetTotal []float64
}

func (h *History) Add(cpuPercent, memoryPercent, netRX, netTX float64) {
	h.CPU = appendBounded(h.CPU, cpuPercent)
	h.Memory = appendBounded(h.Memory, memoryPercent)
	h.NetRX = appendBounded(h.NetRX, netRX)
	h.NetTX = appendBounded(h.NetTX, netTX)
	h.NetTotal = appendBounded(h.NetTotal, netRX+netTX)
}

func (h *History) Reset() {
	h.CPU = nil
	h.Memory = nil
	h.Swap = nil
	h.Load = nil
	h.Disk = nil
	h.NetRX = nil
	h.NetTX = nil
	h.NetTotal = nil
}

func (h *History) Clone() History {
	return History{
		CPU: append([]float64(nil), h.CPU...), Memory: append([]float64(nil), h.Memory...),
		Swap: append([]float64(nil), h.Swap...), Load: append([]float64(nil), h.Load...),
		Disk: append([]float64(nil), h.Disk...), NetRX: append([]float64(nil), h.NetRX...),
		NetTX: append([]float64(nil), h.NetTX...), NetTotal: append([]float64(nil), h.NetTotal...),
	}
}

func appendBounded(values []float64, value float64) []float64 {
	values = append(values, value)
	if len(values) > MaxHistoryPoints {
		values = append([]float64(nil), values[len(values)-MaxHistoryPoints:]...)
	}
	return values
}
