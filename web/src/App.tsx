import { Navigate, Outlet, Route, Routes, useLocation } from "react-router-dom";

import { useAuth } from "./auth/auth-context";
import { AppLayout } from "./components/AppLayout";
import { LedgerPage } from "./features/ledger/LedgerPage";
import { PaymentDetailPage } from "./features/payments/PaymentDetailPage";
import { PaymentsPage } from "./features/payments/PaymentsPage";
import { ProvidersPage } from "./features/providers/ProvidersPage";
import { ReconciliationPage } from "./features/reconciliation/ReconciliationPage";
import { RiskPage } from "./features/risk/RiskPage";
import { WebhooksPage } from "./features/webhooks/WebhooksPage";
import { AuthCallbackPage } from "./pages/AuthCallbackPage";
import { LoginPage } from "./pages/LoginPage";

function RequireAuth() {
  const { session } = useAuth();
  const location = useLocation();
  if (!session) {
    return <Navigate to="/login" replace state={{ from: location }} />;
  }
  return <Outlet />;
}

export function App() {
  return (
    <Routes>
      <Route path="/login" element={<LoginPage />} />
      <Route path="/auth/callback" element={<AuthCallbackPage />} />
      <Route element={<RequireAuth />}>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Navigate to="/payments" replace />} />
          <Route path="/payments" element={<PaymentsPage />} />
          <Route path="/payments/:id" element={<PaymentDetailPage />} />
          <Route path="/ledger" element={<LedgerPage />} />
          <Route path="/reconciliation" element={<ReconciliationPage />} />
          <Route path="/providers" element={<ProvidersPage />} />
          <Route path="/webhooks" element={<WebhooksPage />} />
          <Route path="/risk" element={<RiskPage />} />
        </Route>
      </Route>
      <Route path="*" element={<Navigate to="/payments" replace />} />
    </Routes>
  );
}
