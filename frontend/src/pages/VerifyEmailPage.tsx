import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router-dom'
import { verifyEmail } from '../api/endpoints'
import Alert from '../components/Alert'
import Brand from '../components/Brand'
import Button, { buttonClass } from '../components/Button'
import { errorMessage } from '../lib/format'

// The page a verification e-mail's link opens: consume the single-use token
// and mark the address verified. Without a token there is nothing to verify.
export default function VerifyEmailPage() {
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const qc = useQueryClient()
  const verify = useMutation({
    mutationFn: () => verifyEmail(token),
    // The app shell's banner reads the cached /me; refresh it so the nudge
    // is gone when a signed-in visitor comes back from the link.
    onSuccess: () => qc.invalidateQueries({ queryKey: ['me'] }),
  })

  return (
    <main className="mx-auto grid min-h-dvh max-w-[1280px] items-center px-6 py-12 sm:px-8">
      <div className="flex w-full max-w-md flex-col items-start gap-6">
        <p className="cn-nav__brand m-0"><Brand /></p>
        <h1 className="t-display-xl page-title">Verify your e-mail address</h1>
        {!token && (
          <p role="alert" className="t-body m-0">
            This page needs the link from your verification e-mail. Sign in and send a fresh one from the banner.
          </p>
        )}
        {verify.data && (
          <p role="status" className="t-body m-0">{verify.data.message}</p>
        )}
        {token && !verify.data && !verify.isError && (
          <Button disabled={verify.isPending} onClick={() => verify.mutate()}>
            Verify my e-mail address
          </Button>
        )}
        {verify.isError && <Alert message={errorMessage(verify.error)} />}
        <Link to="/" className={buttonClass('secondary')}>Back to Concession</Link>
      </div>
    </main>
  )
}