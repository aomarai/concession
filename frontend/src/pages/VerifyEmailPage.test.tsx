import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import VerifyEmailPage from './VerifyEmailPage'
import { ApiError } from '../api/client'
import * as api from '../api/endpoints'
import { renderWithProviders } from '../test/utils'

vi.mock('../api/endpoints')

const backLink = () => screen.getByRole('link', { name: /back to concession/i })

describe('VerifyEmailPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('asks for the e-mailed link when there is no token', () => {
    renderWithProviders(<VerifyEmailPage />)
    expect(screen.getByRole('alert')).toHaveTextContent(/needs the link from your verification e-mail/i)
    expect(backLink()).toHaveAttribute('href', '/')
    expect(screen.queryByRole('button', { name: /verify my e-mail address/i })).not.toBeInTheDocument()
  })

  it('consumes the token and offers the way back', async () => {
    vi.mocked(api.verifyEmail).mockResolvedValue({ message: 'E-mail address verified.' })
    renderWithProviders(<VerifyEmailPage />, { route: '/verify?token=tok123' })

    await userEvent.click(screen.getByRole('button', { name: /verify my e-mail address/i }))

    expect(api.verifyEmail).toHaveBeenCalledWith('tok123')
    expect(await screen.findByRole('status')).toHaveTextContent(/e-mail address verified/i)
    expect(screen.queryByRole('button', { name: /verify my e-mail address/i })).not.toBeInTheDocument()
    expect(backLink()).toHaveAttribute('href', '/')
  })

  it('shows the API error for an unusable token', async () => {
    vi.mocked(api.verifyEmail).mockRejectedValue(new ApiError(400, 'invalid_token', 'That verification link is not valid, has expired or was already used'))
    renderWithProviders(<VerifyEmailPage />, { route: '/verify?token=bad' })

    await userEvent.click(screen.getByRole('button', { name: /verify my e-mail address/i }))

    expect(await screen.findByRole('alert')).toHaveTextContent(/not valid, has expired or was already used/i)
    expect(screen.queryByRole('button', { name: /verify my e-mail address/i })).not.toBeInTheDocument()
  })
})