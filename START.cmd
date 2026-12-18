@echo off
setlocal
cd /d "%~dp0"
if exist ".venv\Scripts\python.exe" goto deps
where py >nul 2>&1
if errorlevel 1 goto pythonpath
py -3 -m venv .venv
if errorlevel 1 goto fail
goto deps
:pythonpath
python -m venv .venv
if errorlevel 1 goto fail
:deps
".venv\Scripts\python.exe" -c "import torch,numpy" >nul 2>&1
if not errorlevel 1 goto run
".venv\Scripts\python.exe" -m pip install -r requirements-ml.txt
if errorlevel 1 goto fail
:run
".venv\Scripts\python.exe" launch.py %*
if errorlevel 1 goto fail
exit /b 0
:fail
echo Startup failed. Check the error above.
pause
exit /b 1
