import { Bar, BarChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'

export default function AnalyticsChart({ indexes }: { indexes: Record<string, number> }) {
  return <div className="card chart">
    <h2>Queries by index</h2>
    <ResponsiveContainer width="100%" height={250}>
      <BarChart data={Object.entries(indexes).map(([name, count]) => ({ name, count }))}>
        <XAxis dataKey="name" /><YAxis allowDecimals={false} /><Tooltip />
        <Bar dataKey="count" fill="var(--accent)" />
      </BarChart>
    </ResponsiveContainer>
  </div>
}
