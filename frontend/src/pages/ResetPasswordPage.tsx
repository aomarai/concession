import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useMutation } from '@tanstack/react-query'
import { resetPassword } from '../api/endpoints'
import Alert from '../components/Alert'
import Brand from '../components/Brand'
import Button, { buttonClass } from '../components/Button'
import { errorMessage } from '../lib/format'

// The page a reset e-mail's link opens: trade the single-use token for a new
// password. Without a token there is no reset to complete.
export default function ResetPasswordPage() {
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [mismatch, setMismatch] = useState(false)

  const reset = useMutation({ mutationFn: () => resetPassword(token, password) })

  return (
    <main className="mx-auto grid min-h-dvh max-w-[1280px] items-center px-6 py-12 sm:px-8">
      <div className="flex w-full max-w-md flex-col items-start gap-6">
        <p className="cn-nav__brand m-0"><Brand /></p>
        <h1 className="t-display-xl page-title">Reset your password</h1>
        {!token && (
          <p role="alert" className="t-body m-0">
            This page needs the link from your reset e-mail. Request a new one from the sign-in page.
          </p>
        )}
        {reset.data && (
          <p role="status" className="t-body m-0">{reset.data.message}</p>
        )}
        {token && !reset.data && (
          <form
            className="flex w-full flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault()
              if (password !== confirmation) {
                setMismatch(true)
                return
              }
              setMismatch(false)
              reset.mutate()
            }}
          >
            <label className="cn-field">
              New password
              <input
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoComplete="new-password"
                className="cn-input"
              />
              <span className="t-body-s text-ink-muted">At least 12 characters.</span>
            </label>
            <label className="cn-field">
              Repeat new password
              <input
                type="password"
                value={confirmation}
                onChange={(e) => setConfirmation(e.target.value)}
                autoComplete="new-password"
                className="cn-input"
              />
            </label>
            {mismatch && <Alert message="The two passwords do not match." />}
            {reset.isError && <Alert message={errorMessage(reset.error)} />}
            <div className="flex flex-wrap items-center gap-2">
              <Button type="submit" disabled={reset.isPending}>Set new password</Button>
            </div>
          </form>
        )}
        <Link to="/" className={buttonClass('secondary')}>Back to sign in</Link>
      </div>
    </main>
  )
}