package compiler

import "testing"

// These small, domain-neutral programs back the landing page's compiler
// benchmark. Keep them independent from the repository's example contracts.
func BenchmarkCompilePlaygroundPrograms(b *testing.B) {
	workloads := []struct {
		name   string
		source string
	}{
		{
			name: "ScalarState",
			source: `contract ScalarState {
    state:
        value: u256

    pub fn set(value: u256) {
        self.value = value
    }

    view fn get() -> u256 {
        return self.value
    }
}`,
		},
		{
			name: "AddressMap",
			source: `contract AddressMap {
    state:
        balances: map[address, u256]

    pub fn set(account: address, value: u256) {
        self.balances[account] = value
    }

    view fn get(account: address) -> u256 {
        return self.balances[account]
    }
}`,
		},
		{
			name: "StateAndEvent",
			source: `contract StateEvent {
    event Changed { value: u256 }

    state:
        value: u256

    pub fn set(value: u256) {
        self.value = value
        emit Changed { value: value }
    }
}`,
		},
	}

	for _, workload := range workloads {
		b.Run(workload.name, func(b *testing.B) {
			bytecode, err := compilePipelineBytecode(workload.source)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(workload.source)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := compilePipelineBytecode(workload.source); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(bytecode)), "bytecode-B")
		})
	}
}
