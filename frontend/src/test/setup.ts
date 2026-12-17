import '@testing-library/jest-dom/vitest'

// jsdom does not implement object URLs; tests that trigger a download spy on
// these stubs (the guard keeps the file working if jsdom ever ships them).
if (typeof URL.createObjectURL !== 'function') {
  URL.createObjectURL = () => 'blob:mock'
  URL.revokeObjectURL = () => {}
}
