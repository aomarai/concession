import { fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import ListsPage from './ListsPage'
import { ApiError } from '../api/client'
import * as api from '../api/endpoints'
import type { WatchlistSummary } from '../api/types'
import { renderWithProviders, watchlistPage } from '../test/utils'

vi.mock('../api/endpoints')

const list: WatchlistSummary = {
  id: 'l1', owner_id: 'u1', title: 'Friday night', description: 'cozy', privacy: 'private',
  type: 'movie', role: 'owner', item_count: 3,
}

afterEach(() => vi.restoreAllMocks())

describe('ListsPage', () => {
  it('lists watchlists with links', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([list]))
    renderWithProviders(<ListsPage />)
    const link = await screen.findByRole('link', { name: /friday night/i })
    expect(link).toHaveAttribute('href', '/lists/l1')
    expect(screen.getByText(/3 titles/i)).toBeInTheDocument()
  })

  it('singularizes one title', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([{ ...list, item_count: 1 }]))
    renderWithProviders(<ListsPage />)
    expect(await screen.findByText(/1 title\b/i)).toBeInTheDocument()
  })

  it('shows an empty state', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    renderWithProviders(<ListsPage />)
    expect(await screen.findByText(/no lists yet/i)).toBeInTheDocument()
  })

  it('shows load errors', async () => {
    vi.mocked(api.listWatchlists).mockRejectedValue(new ApiError(500, 'internal', 'db down'))
    renderWithProviders(<ListsPage />)
    expect(await screen.findByRole('alert')).toHaveTextContent('db down')
  })

  it('creates a list and refreshes', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValueOnce(watchlistPage([]))
    vi.mocked(api.createWatchlist).mockResolvedValue(list)
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([list]))

    await userEvent.type(screen.getByLabelText('Title'), 'Friday night')
    await userEvent.selectOptions(screen.getByLabelText('Type'), 'show')
    await userEvent.click(screen.getByRole('button', { name: /create list/i }))

    expect(api.createWatchlist).toHaveBeenCalledWith({ title: 'Friday night', type: 'show' })
    expect(await screen.findByRole('link', { name: /friday night/i })).toBeInTheDocument()
    expect(screen.getByLabelText('Title')).toHaveValue('')
  })

  it('shows create errors', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    vi.mocked(api.createWatchlist).mockRejectedValue(new ApiError(400, 'bad_request', 'Title is required'))
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    await userEvent.type(screen.getByLabelText('Title'), '  ')
    await userEvent.click(screen.getByRole('button', { name: /create list/i }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Title is required')
  })

  it('labels show lists', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([{ ...list, type: 'show' }]))
    renderWithProviders(<ListsPage />)
    expect(await screen.findByText('TV shows')).toBeInTheDocument()
  })

  it('exports the watchlists as a JSON download', async () => {
    const data = {
      version: 1,
      watchlists: [{ title: 'Friday night', description: 'cozy', type: 'movie' as const, items: [{ tmdb_id: 603, notes: 'x' }] }],
    }
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([list]))
    vi.mocked(api.exportWatchlists).mockResolvedValue(data)
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:export')
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockReturnValue(undefined)
    renderWithProviders(<ListsPage />)
    await screen.findByRole('link', { name: /friday night/i })
    await userEvent.click(screen.getByRole('button', { name: /export lists/i }))
    expect(api.exportWatchlists).toHaveBeenCalled()
    expect(createObjectURL).toHaveBeenCalledTimes(1)
    const blob = createObjectURL.mock.calls[0][0] as Blob
    expect(JSON.parse(await blob.text())).toEqual(data)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:export')
  })

  it('imports lists from a picked JSON file', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    vi.mocked(api.importWatchlists).mockResolvedValue({ watchlists: [{ title: 'Friday night', items: 1, skipped: 0 }] })
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    const body = { version: 1, watchlists: [{ title: 'Friday night', description: 'cozy', type: 'movie', items: [{ tmdb_id: 603, notes: '' }] }] }
    await userEvent.upload(
      screen.getByLabelText(/import lists from a json file/i),
      new File([JSON.stringify(body)], 'watchlists.json', { type: 'application/json' }),
    )
    expect(api.importWatchlists).toHaveBeenCalledWith(body)
    expect(await screen.findByText(/lists imported/i)).toBeInTheDocument()
    await vi.waitFor(() => expect(api.listWatchlists).toHaveBeenCalledTimes(2))
  })

  it('rejects a file that is not a JSON export', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    await userEvent.upload(
      screen.getByLabelText(/import lists from a json file/i),
      new File(['nope'], 'bad.json', { type: 'application/json' }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent(/could not be read/i)
    expect(api.importWatchlists).not.toHaveBeenCalled()
  })

  it('ignores a cancelled file selection', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    fireEvent.change(screen.getByLabelText(/import lists from a json file/i), { target: { files: [] } })
    expect(api.importWatchlists).not.toHaveBeenCalled()
  })

  it('shows import errors', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    vi.mocked(api.importWatchlists).mockRejectedValue(new ApiError(400, 'bad_request', 'no lists to import'))
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    await userEvent.upload(
      screen.getByLabelText(/import lists from a json file/i),
      new File([JSON.stringify({ version: 1, watchlists: [] })], 'e.json', { type: 'application/json' }),
    )
    expect(await screen.findByRole('alert')).toHaveTextContent('no lists to import')
  })

  it('shows export errors', async () => {
    vi.mocked(api.listWatchlists).mockResolvedValue(watchlistPage([]))
    vi.mocked(api.exportWatchlists).mockRejectedValue(new ApiError(500, 'internal', 'db down'))
    renderWithProviders(<ListsPage />)
    await screen.findByText(/no lists yet/i)
    await userEvent.click(screen.getByRole('button', { name: /export lists/i }))
    expect(await screen.findByRole('alert')).toHaveTextContent('db down')
  })

  it('pages through lists', async () => {
    vi.mocked(api.listWatchlists).mockImplementation((page = 1) =>
      Promise.resolve(watchlistPage([{ ...list, id: `l${page}`, title: `List ${page}` }], { page, total: 45 })),
    )
    renderWithProviders(<ListsPage />)
    await screen.findByRole('link', { name: 'List 1' })
    expect(screen.getByText('Page 1 of 3')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Previous' })).toBeDisabled()
    await userEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(await screen.findByRole('link', { name: 'List 2' })).toBeInTheDocument()
    expect(api.listWatchlists).toHaveBeenLastCalledWith(2)
    await userEvent.click(screen.getByRole('button', { name: 'Previous' }))
    expect(await screen.findByRole('link', { name: 'List 1' })).toBeInTheDocument()
  })
})
