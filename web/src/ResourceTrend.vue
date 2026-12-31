<script setup lang="ts">
import { computed } from 'vue'
interface Metrics {
  At: number
  CPU: number
  Memory: number
}
const props = defineProps<{ samples: Metrics[]; latest: Metrics }>()
const series = computed(() => {
  const end = props.latest.At
  const sorted = props.samples
    .filter((s) => s.At >= end - 3600 && s.At <= end)
    .sort((a, b) => a.At - b.At)
  return (['CPU', 'Memory'] as const).map((key) => {
    const segments: string[][] = []
    let count = 0
    let previous = 0
    for (const s of sorted) {
      if (s[key] < 0) {
        previous = 0
        continue
      }
      const x = 600 - (end - s.At) / 6,
        y = 100 - s[key]
      if (!previous || s.At - previous >= 125) segments.push([])
      segments[segments.length - 1].push(x + ' ' + y)
      previous = s.At
      count++
    }
    // Keep isolated readings visible, without thickening every vertex on
    // continuous lines or interpolating across missing reports.
    const path = segments.map((run) => 'M' + run.join('L')).join('')
    const dots = segments
      .filter((run) => run.length === 1)
      .map(([pos]) => 'M' + pos + 'h.01')
      .join('')
    return { key, path, dots, count }
  })
})
</script>
<template>
  <div class="plot">
    <div class="legend">
      <span
        >CPU <b>{{ latest.CPU < 0 ? '—' : latest.CPU + '%' }}</b></span
      ><span
        >内存 <b>{{ latest.Memory < 0 ? '—' : latest.Memory + '%' }}</b></span
      >
    </div>
    <div v-if="series.some((s) => s.count > 1)" class="chart">
      <div class="axis"><span>100%</span><span>50%</span><span>0%</span></div>
      <svg
        viewBox="0 0 600 100"
        preserveAspectRatio="none"
        shape-rendering="geometricPrecision"
        role="img"
        aria-label="最后上报前一小时 CPU 和内存使用率"
      >
        <path
          d="M0 0H600M0 50H600M0 100H600"
          stroke="var(--line)"
          stroke-dasharray="4 4"
          stroke-width="1"
          vector-effect="non-scaling-stroke"
        />
        <g
          v-for="s in series"
          :key="s.key"
          :stroke="s.key === 'CPU' ? 'var(--green)' : 'var(--blue)'"
          fill="none"
          stroke-linecap="round"
          stroke-linejoin="round"
        >
          <path
            :d="s.path"
            vector-effect="non-scaling-stroke"
            stroke-width="2"
          />
          <path
            v-if="s.dots"
            :d="s.dots"
            vector-effect="non-scaling-stroke"
            stroke-width="4"
          />
        </g>
      </svg>
      <div class="ticks">
        <span>60 分钟前</span><span>30 分钟前</span><span>最后上报</span>
      </div>
    </div>
    <p v-else class="waiting">等待更多样本，每分钟记录一次。</p>
  </div>
</template>
