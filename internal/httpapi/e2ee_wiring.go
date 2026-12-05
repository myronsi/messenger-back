package httpapi

import "net/http"

func (s *Server) GetE2EEAccountData(w http.ResponseWriter, r *http.Request, pType string, params GetE2EEAccountDataParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.GetE2EEAccountData(w, r, pType, params)
}

func (s *Server) PutE2EEAccountData(w http.ResponseWriter, r *http.Request, pType string, params PutE2EEAccountDataParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.PutE2EEAccountData(w, r, pType, params)
}

func (s *Server) ClaimE2EEKeys(w http.ResponseWriter, r *http.Request, params ClaimE2EEKeysParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.ClaimE2EEKeys(w, r, params)
}

func (s *Server) UploadE2EESigningKeys(w http.ResponseWriter, r *http.Request, params UploadE2EESigningKeysParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.UploadE2EESigningKeys(w, r, params)
}

func (s *Server) QueryE2EEKeys(w http.ResponseWriter, r *http.Request, params QueryE2EEKeysParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.QueryE2EEKeys(w, r, params)
}

func (s *Server) UploadE2EESignatures(w http.ResponseWriter, r *http.Request, params UploadE2EESignaturesParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.UploadE2EESignatures(w, r, params)
}

func (s *Server) UploadE2EEKeys(w http.ResponseWriter, r *http.Request, params UploadE2EEKeysParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.UploadE2EEKeys(w, r, params)
}

func (s *Server) GetE2EEBackupKeys(w http.ResponseWriter, r *http.Request, params GetE2EEBackupKeysParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.GetE2EEBackupKeys(w, r, params)
}

func (s *Server) PutE2EEBackupKeys(w http.ResponseWriter, r *http.Request, params PutE2EEBackupKeysParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.PutE2EEBackupKeys(w, r, params)
}

func (s *Server) GetCurrentE2EEBackup(w http.ResponseWriter, r *http.Request, params GetCurrentE2EEBackupParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.GetCurrentE2EEBackup(w, r, params)
}

func (s *Server) CreateE2EEBackup(w http.ResponseWriter, r *http.Request, params CreateE2EEBackupParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.CreateE2EEBackup(w, r, params)
}

func (s *Server) GetE2EEBackup(w http.ResponseWriter, r *http.Request, version E2EEBackupVersionPath, params GetE2EEBackupParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.GetE2EEBackup(w, r, version, params)
}

func (s *Server) UpdateE2EEBackup(w http.ResponseWriter, r *http.Request, version E2EEBackupVersionPath, params UpdateE2EEBackupParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.UpdateE2EEBackup(w, r, version, params)
}

func (s *Server) DeleteE2EEBackup(w http.ResponseWriter, r *http.Request, version E2EEBackupVersionPath, params DeleteE2EEBackupParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.DeleteE2EEBackup(w, r, version, params)
}

func (s *Server) SyncE2EE(w http.ResponseWriter, r *http.Request, params SyncE2EEParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.SyncE2EE(w, r, params)
}

func (s *Server) SendE2EEToDevice(w http.ResponseWriter, r *http.Request, eventType string, txnId string, params SendE2EEToDeviceParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.SendE2EEToDevice(w, r, eventType, txnId, params)
}

func (s *Server) ReauthenticateE2EE(w http.ResponseWriter, r *http.Request, params ReauthenticateE2EEParams) {
	if s.e2ee == nil {
		notImplemented(w, r)
		return
	}
	s.e2ee.ReauthenticateE2EE(w, r, params)
}
