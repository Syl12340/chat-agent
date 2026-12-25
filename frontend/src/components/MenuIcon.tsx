const paths = {
  compose: 'M11 4H6a3 3 0 0 0-3 3v11a3 3 0 0 0 3 3h11a3 3 0 0 0 3-3v-5M9 15l1-4 8-8a2 2 0 0 1 3 3l-8 8z',
  panel: 'M5 4h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V6q0-2 2-2M14 4v16M7 9h3M7 13h3',
  library: 'M4 4v16M9 4v16M14 5l4-1 3 15-4 1z',
  export: 'M12 3v12m-5-5 5 5 5-5M4 15v3a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-3',
  compress: 'M4 4h16M4 20h16M12 7v10m-4-6 4-4 4 4m-8 2 4 4 4-4',
  reset: 'M3 5v6h6M3.5 10a9 9 0 1 1 2 8',
  trash: 'M3 6h18M9 6V3h6v3M6 6l1 13q0 2 2 2h6q2 0 2-2l1-13M10 10v7m4-7v7',
  settings: 'M9 4l1-2h4l1 2 2 1 2.5-.2 2 3.4L20 11v2l1.5 2.8-2 3.4L17 19l-2 1-1 2h-4l-1-2-2-1-2.5.2-2-3.4L4 13v-2L2.5 8.2l2-3.4L7 5zM15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0',
  photo: 'M6 3h12q3 0 3 3v12q0 3-3 3H6q-3 0-3-3V6q0-3 3-3M3 16l5-5 6 6m-2-2 4-4 5 5M16 7.5a1.5 1.5 0 1 1-3 0 1.5 1.5 0 1 1 3 0',
  camera: 'M5 7h2l2-3h6l2 3h2q3 0 3 3v7q0 3-3 3H5q-3 0-3-3v-7q0-3 3-3M16 13a4 4 0 1 1-8 0 4 4 0 1 1 8 0',
  mic: 'M9 6a3 3 0 0 1 6 0v6a3 3 0 0 1-6 0zM5 11a7 7 0 0 0 14 0M12 18v3',
  courseware: 'M6 21a3 3 0 0 1-3-3V6a3 3 0 0 1 3-3h14v13H6a2.5 2.5 0 0 0 0 5h14M18 16v5M8 8h7',
  tasks: 'M3 6l2 2 4-5m3 3h9M3 16l2 2 4-5m3 3h9',
  jobs: 'M21 12a9 9 0 1 1-9-9v9zM16 2.8A9 9 0 0 1 21.2 8H16z',
  activities: 'M6 5h12q3 0 3 3v10q0 3-3 3H6q-3 0-3-3V8q0-3 3-3M8 3v4m8-4v4M3 11h18M8 16h3',
  care: 'M12 21 4 13C-2 6 7 0 12 7c5-7 14-1 8 6z',
  general: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 3v18M15 7v10m3-7v4',
  roles: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0M4 21a8 6 0 0 1 16 0',
  memory: 'M7 3h10q2 0 2 2v16l-7-5-7 5V5q0-2 2-2',
  sandbox: 'M5 4h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V6q0-2 2-2M7 9l3 3-3 3m6 0h4',
  channels: 'M3 20l1-5a8 8 0 0 1 8-12 9 8 0 1 1-4 15zM8 11h8',
  models: 'M4 19v-7m8 7V4m8 15V9',
  devices: 'M7 17H4q-2 0-2-2V6q0-2 2-2h12q2 0 2 2M6 20h5m-2-3v3M14 10h8v11h-8z',
  next: 'M9 5l7 7-7 7',
  close: 'M6 6l12 12M18 6 6 18',
}

export function MenuIcon({ name, size = 20 }: { name: keyof typeof paths; size?: number }) {
  return <svg width={size} height={size} aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round"><path d={paths[name]} /></svg>
}
