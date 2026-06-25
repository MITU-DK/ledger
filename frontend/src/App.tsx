import { BrowserRouter as Router, Routes, Route } from 'react-router-dom';
import { Header } from './components/Header';
import { Home } from './pages/Home';
import { AuditTrail } from './pages/AuditTrail';

function App() {
  return (
    <Router>
      <div className="min-h-screen p-8 max-w-6xl mx-auto">
        <Header />
        <main>
          <Routes>
            <Route path="/" element={<Home />} />
            <Route path="/audit/:accountId" element={<AuditTrail />} />
          </Routes>
        </main>
      </div>
    </Router>
  );
}

export default App;
