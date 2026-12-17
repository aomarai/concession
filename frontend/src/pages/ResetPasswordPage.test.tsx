import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import ResetPasswordPage from './ResetPasswordPage'
import { ApiError } from '../api/client'
import * as api from '../api/endpoints'
import { renderWithProviders } from '../test/utils'

vi.mock('../api/endpoints')

const backLink = () => screen.getByRole('link', { name: /back to sign in/i })

describe('ResetPasswordPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('asks for the e-mailed link when there is no token', () => {
    renderWithProviders(<ResetPasswordPage />)
    expect(screen.getByRole('alert')).toHaveTextContent(/needs the link from your reset e-mail/i)
    expect(backLink()).toHaveAttribute('href', '/')
  })

  it('sets the new password and offers the way back', async () => {
    vi.mocked(api.resetPassword).mockResolvedValue({ message: 'Password updated. Sign in with your new password.' })
    renderWithProviders(<ResetPasswordPage />, { route: '/reset?token=tok123' })

    await userEvent.type(screen.getByLabelText(/^new password/i), 'correct horse battery')
    await userEvent.type(screen.getByLabelText(/repeat new password/i), 'correct horse battery')
    await userEvent.click(screen.getByRole('button', { name: /set new password/i }))

    expect(api.resetPassword).toHaveBeenCalledWith('tok123', 'correct horse battery')
    expect(await screen.findByRole('status')).toHaveTextContent(/password updated/i)
    expect(screen.queryByRole('button', { name: /set new password/i })).not.toBeInTheDocument()
    expect(backLink()).toHaveAttribute('href', '/')
  })

  it('refuses mismatched passwords without calling the API', async () => {
    renderWithProviders(<ResetPasswordPage />, { route: '/reset?token=tok123' })

    await userEvent.type(screen.getByLabelText(/^new password/i), 'correct horse battery')
    await userEvent.type(screen.getByLabelText(/repeat new password/i), 'a different one')
    await userEvent.click(screen.getByRole('button', { name: /set new password/i }))

    expect(await screen.findByText(/the two passwords do not match/i)).toBeInTheDocument()
    expect(api.resetPassword).not.toHaveBeenCalled()
  })

  it('clears the mismatch and shows the API error', async () => {
    vi.mocked(api.resetPassword).mockRejectedValue(new ApiError(400, 'invalid_token', 'That reset link is not valid, has expired or was already used'))
    renderWithProviders(<ResetPasswordPage />, { route: '/reset?token=bad' })

    await userEvent.type(screen.getByLabelText(/^new password/i), 'correct horse battery')
    await userEvent.type(screen.getByLabelText(/repeat new password/i), 'a different one')
    await userEvent.click(screen.getByRole('button', { name: /set new password/i }))
    expect(await screen.findByText(/do not match/i)).toBeInTheDocument()

    await userEvent.clear(screen.getByLabelText(/repeat new password/i))
    await userEvent.type(screen.getByLabelText(/repeat new password/i), 'correct horse battery')
    await userEvent.click(screen.getByRole('button', { name: /set new password/i }))
    expect(await screen.findByText(/not valid, has expired or was already used/i)).toBeInTheDocument()
  })
})